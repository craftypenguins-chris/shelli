package daemon

import (
	"bytes"
	"strconv"
)

// A frame capture is fed by the PTY reader, before history storage. It
// retains only bounded command output and a possible split marker. The
// session lock protects the capture; consumers never rescan the transcript.
const maxFrameOutput = 8 * 1024 * 1024

type frameCapture struct {
	prefix []byte
	pending []byte
	output []byte
	limit int
	dropped int64
	started,done,rejected bool
	exitCode int
}

func newFrameCapture(id string,limit int) *frameCapture {
	return &frameCapture{prefix:[]byte("\x1e"+id+":"),limit:limit}
}

func (f *frameCapture) appendOutput(data []byte) {
	if !f.started || len(data)==0 { return }
	n:=min(len(data),max(0,f.limit-len(f.output)))
	f.output=append(f.output,data[:n]...)
	f.dropped+=int64(len(data)-n)
}

func suffixPrefix(data,prefix []byte) int {
	for n:=min(len(data),len(prefix)-1);n>0;n-- {
		if bytes.Equal(data[len(data)-n:],prefix[:n]) { return n }
	}
	return 0
}

// Feed accepts arbitrary read boundaries. A malformed or unrelated marker
// is ordinary output once a frame has begun. Only our exact nonce and valid
// completion code terminate a capture.
func (f *frameCapture) feed(data []byte) {
	if f.done || len(data)==0 { return }
	if len(f.pending)>0 {
		data=append(f.pending,data...)
		f.pending=nil
	}
	for len(data)>0 {
		at:=bytes.Index(data,f.prefix)
		if at<0 {
			n:=suffixPrefix(data,f.prefix)
			f.appendOutput(data[:len(data)-n])
			f.pending=append(f.pending[:0],data[len(data)-n:]...)
			return
		}
		f.appendOutput(data[:at])
		data=data[at:]
		body:=data[len(f.prefix):]
		end:=bytes.IndexByte(body,0x1f)
		if end<0 && len(body)<=5 {
			f.pending=append(f.pending[:0],data...)
			return
		}
		if end>=0 && end<=5 {
			marker:=body[:end]
			if !f.started && bytes.Equal(marker,[]byte("B")) {
				f.started=true
				data=body[end+1:]
				continue
			}
			if f.started && len(marker)>=3 && len(marker)<=5 && (marker[0]=='E' || marker[0]=='R') && marker[1]==':' {
				digits:=marker[2:]
				valid:=true
				for _,b:=range digits { if b<'0' || b>'9' { valid=false } }
				code,err:=strconv.Atoi(string(digits))
				if valid && err==nil && code<=255 && (marker[0]!='R' || code==125) {
					f.done=true; f.exitCode=code; f.rejected=marker[0]=='R'
					return
				}
			}
		}
		// Not a valid marker. Advance one byte so overlapping candidates
		// cannot hide a subsequent valid marker.
		f.appendOutput(data[:1])
		data=data[1:]
	}
}

func (f *frameCapture) result() ShellResult {
	return ShellResult{Output:string(f.output),ExitCode:f.exitCode,Completed:f.done,GuardRejected:f.rejected,OutputTruncated:f.dropped>0,DroppedBytes:f.dropped}
}

// All helpers below are called with Server.mu held.
func (h *sessionHandle) registerFrame(id string,limit int) *frameCapture {
	if h.frames==nil { h.frames=make(map[string]*frameCapture) }
	f:=newFrameCapture(id,limit)
	h.frames[id]=f
	return f
}

func (h *sessionHandle) observeFrames(data []byte) {
	for _,f:=range h.frames { f.feed(data) }
	// Readiness is a suffix property, independent of retained history.
	const maxTail=512
	if len(data)>=maxTail { h.terminalTail=string(data[len(data)-maxTail:]); return }
	h.terminalTail+=string(data)
	if len(h.terminalTail)>maxTail { h.terminalTail=h.terminalTail[len(h.terminalTail)-maxTail:] }
}
