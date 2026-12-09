package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

const MaxStreamProbe = 256 * 1024
const streamChunk = 64 * 1024
const streamHeaderSize = 117

// Entire wire alphabet is ASCII alphanumeric, hyphen and underscore.
// In particular, no newline, control character, whitespace, shell
// metacharacter or Docker/SSH control-key sequence can be introduced
// by a payload, its checksum or a header.
func streamPacket(id string, kind byte, seq int, data []byte) []byte {
	d := sha256.Sum256(data)
	header := fmt.Sprintf("SLA2%s%c%08x%08x%x",id,kind,seq,len(data),d)
	return []byte(header+base64.RawURLEncoding.EncodeToString(data))
}

func streamChunks(data []byte) [][]byte {
	var chunks [][]byte
	for offset:=0;offset<len(data); {
		end:=min(offset+streamChunk,len(data))
		chunks=append(chunks,data[offset:end])
		offset=end
	}
	return chunks
}

type streamExpected struct {
	kind byte
	seq int
	data []byte
	wire []byte
}

func newStreamCapture(id string,data []byte) *rawProbeCapture {
	return newPlannedStreamCapture(id,data,streamPlan{mode:streamEchoMode,cancelAfter:-1})
}

func newPlannedStreamCapture(id string,data []byte,plan streamPlan) *rawProbeCapture {
	accepted:=plan.accepted(data)
	r:=newRawProbeCapture(id,len(accepted))
	r.stream=true
	r.expected=append(r.expected,streamExpected{'R',0,nil,streamPacket(id,'R',0,nil)})
	for i,chunk:=range streamChunks(accepted) {
		kind,payload:=plan.response(chunk)
		r.expected=append(r.expected,streamExpected{kind,i+1,payload,streamPacket(id,kind,i+1,payload)})
	}
	d:=sha256.Sum256(accepted)
	_,kind:=plan.closeKinds()
	r.expected=append(r.expected,streamExpected{kind,len(r.expected),d[:],streamPacket(id,kind,len(r.expected),d[:])})
	return r
}

// Change only the unconsumed suffix of the expected response plan at
// a fully acknowledged packet boundary. Called with Server.mu held.
func (r *rawProbeCapture) replaceStreamClose(seq int,digest []byte) error {
	if !r.stream || r.err!=nil || r.count!=seq || seq<1 || seq>=len(r.expected) || r.matched!=0 || len(r.pending)!=0 || len(digest)!=sha256.Size || r.finish.done {
		return fmt.Errorf("invalid stream cancellation boundary")
	}
	r.expected=append(r.expected[:seq],streamExpected{'K',seq,digest,streamPacket(r.id,'K',seq,digest)})
	return nil
}

func (r *rawProbeCapture) finalCount() int {
	if r.stream { return len(r.expected) }
	return 3
}

// Reuse the exact begin-marker and post-close shell framing from T1.
// During the negotiated exchange no bytes are routed to shell parsing.
func (r *rawProbeCapture) consumeStream() {
	for r.count<len(r.expected) {
		e:=r.expected[r.count]
		if e.kind=='F' { r.consumeFilesystemPacket(); return }
		if e.kind=='X' {
			if len(r.pending)!=0 { r.err=fmt.Errorf("unsolicited transaction response"); r.pending=nil }
			return
		}
		want:=e.wire[r.matched:]
		// Check even partial data immediately, without scanning for a
		// new header or accepting any noncanonical encoding.
		n:=min(len(r.pending),len(want))
		if !bytes.Equal(r.pending[:n],want[:n]) {
			r.err=fmt.Errorf("armored protocol response mismatch at sequence %d",e.seq)
			r.pending=nil
			return
		}
		r.pending=r.pending[n:]
		r.matched+=n
		if r.matched<len(e.wire) { return }
		if e.kind=='D' {
			// The exact canonical response bytes match the independently
			// constructed packet, so the echoed bytes and digest match.
			r.echo=append(r.echo,e.data...)
		}
		r.matched=0
		r.count++
	}
}
