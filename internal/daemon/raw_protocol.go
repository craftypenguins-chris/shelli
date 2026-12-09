package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
)

const MaxRawProbe = 65536
const rawHeaderSize = 77 // SLR1 + nonce + kind + seq + length + digest

func rawPacket(id string,kind byte,seq uint32,data []byte) []byte {
	b:=make([]byte,rawHeaderSize+len(data))
	copy(b,"SLR1"+id)
	b[36]=kind
	binary.BigEndian.PutUint32(b[37:41],seq)
	binary.BigEndian.PutUint32(b[41:45],uint32(len(data)))
	d:=sha256.Sum256(data)
	copy(b[45:77],d[:])
	copy(b[77:],data)
	return b
}

// Validate the complete outbound byte stream, including packet headers,
// digests and possible boundary-spanning matches. This is not a general
// binary-transparent Docker channel; production transport must negotiate
// an encoding that cannot trigger relay escape sequences.
func rawProbePackets(id string,size int)(probe,closePacket []byte,err error) {
	probe=rawPacket(id,'P',1,rawFixture(size))
	closePacket=rawPacket(id,'Q',2,nil)
	combined:=make([]byte,0,len(probe)+len(closePacket))
	combined=append(combined,probe...)
	combined=append(combined,closePacket...)
	if bytes.Contains(combined,[]byte(managedDockerDetachBytes)) {
		return nil,nil,fmt.Errorf("UNSUPPORTED: diagnostic packet contains reserved Docker detach sequence")
	}
	return probe,closePacket,nil
}

func rawFixture(n int) []byte {
	b:=make([]byte,n)
	for i:=range b { b[i]=byte(i) }
	return b
}

// The parser only scans for the guarded Bash begin marker before the
// handshake. After that it parses exact binary boundaries; embedded
// terminal markers, control bytes and prompt lookalikes are just data.
// All fields are protected by Server.mu, as for ordinary frame capture.
type rawProbeCapture struct {
	transaction bool
	download bool
	stream bool
	expected []streamExpected
	matched int
	id string
	size int
	pending []byte
	preamble int
	begun bool
	count int
	echo []byte
	err error
	finish *frameCapture
}

func newRawProbeCapture(id string,size int) *rawProbeCapture {
	return &rawProbeCapture{id:id,size:size,finish:newFrameCapture(id,4096)}
}

// Feed returns only post-ACK terminal output, never binary packet bytes.
// No resync on malformed packets; the caller must quarantine.
func (r *rawProbeCapture) feed(data []byte) []byte {
	if r.err!=nil { return nil }
	if r.count==r.finalCount() {
		r.finish.feed(data)
		return data
	}
	r.pending=append(r.pending,data...)
	bad:=func(reason string) []byte {
		r.err=fmt.Errorf("raw protocol %s",reason)
		r.pending=nil
		return nil
	}
	if !r.begun {
		marker:=[]byte("\x1e"+r.id+":B\x1f")
		i:=bytes.Index(r.pending,marker)
		if i<0 {
			n:=suffixPrefix(r.pending,marker)
			r.preamble+=len(r.pending)-n
			if r.preamble>8192 { return bad("begin marker unavailable") }
			r.pending=append([]byte(nil),r.pending[len(r.pending)-n:]...)
			return nil
		}
		r.preamble+=i
		if r.preamble>8192 { return bad("begin marker unavailable") }
		r.begun=true
		r.finish.started=true
		r.pending=r.pending[i+len(marker):]
	}
	if r.stream {
		r.consumeStream()
		if r.err!=nil || r.count<r.finalCount() { return nil }
		tail:=r.pending
		r.pending=nil
		r.finish.feed(tail)
		return tail
	}
	for r.count<3 {
		if len(r.pending)<rawHeaderSize { return nil }
		h:=r.pending[:rawHeaderSize]
		kind:=[]byte{'R','D','A'}[r.count]
		n:=0
		if r.count==1 { n=r.size }
		if !bytes.Equal(h[:36],[]byte("SLR1"+r.id)) || h[36]!=kind ||
			binary.BigEndian.Uint32(h[37:41])!=uint32(r.count) ||
			binary.BigEndian.Uint32(h[41:45])!=uint32(n) {
			return bad("header mismatch")
		}
		if len(r.pending)<rawHeaderSize+n { return nil }
		payload:=r.pending[rawHeaderSize:rawHeaderSize+n]
		d:=sha256.Sum256(payload)
		if !bytes.Equal(d[:],h[45:77]) { return bad("digest mismatch") }
		if kind=='D' {
			if !bytes.Equal(payload,rawFixture(r.size)) { return bad("fixture mismatch") }
			r.echo=append([]byte(nil),payload...)
		}
		r.count++
		r.pending=r.pending[rawHeaderSize+n:]
	}
	tail:=r.pending
	r.pending=nil
	r.finish.feed(tail)
	return tail
}
