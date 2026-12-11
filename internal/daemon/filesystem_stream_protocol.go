package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strconv"
)

// The filesystem response is not known in advance. Decode exactly one
// bounded canonical packet, then require the close ACK for its digest.
// No scanning or recovery on corruption. Reuse the T1/T2 prompt framing.
func newFilesystemStreamCapture(id string) *rawProbeCapture {
	r:=newRawProbeCapture(id,0)
	r.stream=true
	r.expected=[]streamExpected{
		{'R',0,nil,streamPacket(id,'R',0,nil)},
		{'F',1,nil,nil},
		{'A',2,nil,nil},
	}
	return r
}

func (r *rawProbeCapture) consumeFilesystemPacket() bool {
	bad:=func()bool {
		r.err=fmt.Errorf("armored filesystem response integrity failure")
		r.pending=nil
		return false
	}
	seq:=r.expected[r.count].seq
	prefix:=[]byte(fmt.Sprintf("SLA2%sF%08x",r.id,seq))
	n:=min(len(r.pending),len(prefix))
	if !bytes.Equal(r.pending[:n],prefix[:n]) { return bad() }
	if len(r.pending)<streamHeaderSize { return false }
	size,err:=strconv.ParseUint(string(r.pending[45:53]),16,32)
	limit:=uint64(MaxMachinePayload)
	if r.transaction && !r.download { limit=1024 }
	if err!=nil || size>limit || fmt.Sprintf("%08x",size)!=string(r.pending[45:53]) { return bad() }
	end:=streamHeaderSize+base64.RawURLEncoding.EncodedLen(int(size))
	if len(r.pending)<end { return false }
	payload,err:=base64.RawURLEncoding.Strict().DecodeString(string(r.pending[streamHeaderSize:end]))
	if err!=nil || len(payload)!=int(size) || !bytes.Equal(r.pending[:end],streamPacket(r.id,'F',seq,payload)) { return bad() }
	// No ACK can be received before we send the close request. Reject
	// unsolicited trailing data, not just a mismatching digest.
	if len(r.pending)!=end { return bad() }
	r.echo=payload
	r.pending=nil
	if !r.transaction {
		d:=sha256.Sum256(payload)
		r.expected[2]=streamExpected{'A',2,d[:],streamPacket(r.id,'A',2,d[:])}
	}
	r.count++
	return true
}
