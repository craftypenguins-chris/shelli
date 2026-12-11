package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const MaxMachinePayload = 64 * 1024
const maxMachineFrame = ((MaxMachinePayload+2)/3)*4 + 256
const maxMachineOperations = 16

type MachineResult struct {
	OperationID string `json:"operation_id"`
	InstanceID string `json:"instance_id"`
	ContextGeneration int `json:"context_generation"`
	Size int `json:"size"`
	SHA256 string `json:"sha256"`
	Data []byte `json:"data_base64"`
}

// machineCommand is for daemon-generated, bounded producers only. Never
// concatenate user commands into this protocol. Keep all payload bytes in
// the encoded variable; no remote temporary file or raw binary on the PTY.
// The checksum and length are computed from the same encoded bytes sent.
func machineCommand(id,producer string) string {
	return fmt.Sprintf("( export LC_ALL=C; set -o pipefail; _s=$( { %s; } | command head -c %d | command base64 -w0 ) || exit 70; _n=$(builtin printf '%%s' \"$_s\" | command base64 -d | command wc -c) || exit 70; [[ $_n =~ ^[0-9]+$ && $_n -le %d ]] || exit 71; _h=$(builtin printf '%%s' \"$_s\" | command base64 -d | command sha256sum) || exit 70; _h=${_h%%%% *}; builtin printf '\\036%s:P:%%s:%%s\\037%%s\\036%s:Q\\037' \"$_n\" \"$_h\" \"$_s\" ) 2>/dev/null",producer,MaxMachinePayload+1,MaxMachinePayload,id,id)
}

// Decode only a complete, exactly delimited successful frame. Reject
// diagnostics, extra bytes, noncanonical base64, mismatched length/digest,
// and malformed fields. Errors deliberately never include remote content.
func decodeMachine(id string,result ShellResult) (MachineResult,error) {
	bad:=func() (MachineResult,error) { return MachineResult{},fmt.Errorf("machine payload integrity verification failed") }
	if !result.Completed || result.GuardRejected || result.ExitCode!=0 || result.OutputTruncated { return bad() }
	start:="\x1e"+id+":P:"
	end:="\x1e"+id+":Q\x1f"
	if !strings.HasPrefix(result.Output,start) || !strings.HasSuffix(result.Output,end) { return bad() }
	body:=strings.TrimSuffix(strings.TrimPrefix(result.Output,start),end)
	i:=strings.IndexByte(body,0x1f)
	if i<0 || i>80 { return bad() }
	fields:=strings.Split(body[:i],":")
	if len(fields)!=2 || len(fields[1])!=64 { return bad() }
	n,err:=strconv.Atoi(fields[0])
	if err!=nil || n<0 || n>MaxMachinePayload || strconv.Itoa(n)!=fields[0] { return bad() }
	encoded:=body[i+1:]
	if len(encoded)!=base64.StdEncoding.EncodedLen(n) || strings.ContainsAny(encoded,"\r\n") { return bad() }
	data,err:=base64.StdEncoding.Strict().DecodeString(encoded)
	if err!=nil || len(data)!=n || base64.StdEncoding.EncodeToString(data)!=encoded { return bad() }
	digest:=sha256.Sum256(data)
	if hex.EncodeToString(digest[:])!=fields[1] { return bad() }
	return MachineResult{OperationID:id,Size:n,SHA256:fields[1],Data:data},nil
}

// Deterministic binary fixture, generated remotely without writing files.
// Includes NUL, CR/LF, high bytes and terminal/protocol control characters.
const machineFixture = "shelli-private-fixture:\x00\r\n\xff\x80\x1b\x1e\x1f"

func machineProbeProducer(n int) string {
	prefix:=[]byte(machineFixture)
	if n<len(prefix) { prefix=prefix[:n] }
	var escaped strings.Builder
	for _,b:=range prefix { fmt.Fprintf(&escaped,"\\%03o",b) }
	return fmt.Sprintf("builtin printf '%s' && command head -c %d /dev/zero",escaped.String(),n-len(prefix))
}

// All machine traffic is intercepted before history, ordinary frame captures
// or task output. Only the private frame receives bytes. A failed operation
// leaves suppression latched until session destruction, even if delayed
// bytes arrive after its deadline. Never flush private bytes to history.
func (h *sessionHandle) observePrivate(data []byte) {
	if h.privateFrame!=nil { h.privateFrame.feed(data) }
	h.observeTerminalTail(data)
}

func (s *Server) privateRound(l transitionLease,id,input string,guard ShellGuard,prompt string,limit int) (ShellResult,error) {
	wire:=guardedShellFrame(id,input,guard)
	if len(wire)>3500 { return ShellResult{},fmt.Errorf("machine command exceeds safe PTY line length") }
	s.mu.Lock()
	if err:=l.checkLocked(); err!=nil { s.mu.Unlock(); return ShellResult{},err }
	h:=l.h
	if s.stopping || h.managed==nil || childEnded(h.managed) || !h.privateMode || !managedPromptReady(h.terminalTail,prompt) {
		s.mu.Unlock()
		return ShellResult{},fmt.Errorf("machine context not ready")
	}
	f:=newFrameCapture(id,limit)
	h.privateFrame=f
	h.terminalTail=""
	s.mu.Unlock()
	// A long command may encounter PTY backpressure (especially through
	// sudo/SSH relays). Continue only the unaccepted suffix, never replay
	// a command or an accepted byte. The private frame and lease remain
	// reserved throughout, including while waiting for capacity.
	if err:=s.writePrivateLine(l,f,wire); err!=nil { return ShellResult{},err }
	var err error
	for {
		s.mu.Lock()
		err=l.checkLocked()
		if err==nil && (s.stopping || childEnded(h.managed)) { err=fmt.Errorf("machine context lost") }
		if err!=nil { s.mu.Unlock(); return ShellResult{},err }
		if f.done && managedPromptReady(h.terminalTail,prompt) {
			result:=f.result()
			h.privateFrame=nil
			s.mu.Unlock()
			return result,nil
		}
		s.mu.Unlock()
		time.Sleep(25*time.Millisecond)
	}
}

// writePrivateLine sends one already-built physical command line. All
// writes are bounded nonblocking syscalls. Release Server.mu between
// attempts so output capture can drain echo and other sessions progress.
func (s *Server) writePrivateLine(l transitionLease,f *frameCapture,wire string) error {
	return sendPrivateLine([]byte(wire),func(data []byte)(int,error){
		s.mu.Lock()
		defer s.mu.Unlock()
		err:=l.checkLocked()
		h:=l.h
		if err!=nil { return 0,err }
		if s.stopping || h.managed==nil || childEnded(h.managed) || !h.privateMode || h.privateFrame!=f || f.started || f.done {
			return 0,fmt.Errorf("private dispatch context lost")
		}
		if l.requireWriteGrant && (!s.operationPolicy().AllowFilesystemWrites || !filesystemGrantActive(h,time.Now())) { return 0,fmt.Errorf("filesystem write authorization lost") }
		return writePrivateChunk(l.p.File(),data)
	})
}

// write must check the lease/deadline before every attempt and return the
// count accepted by the transport. No retry of a whole line is permitted.
func sendPrivateLine(data []byte,write func([]byte)(int,error)) error {
	for offset:=0; offset<len(data); {
		end:=min(offset+512,len(data))
		n,err:=write(data[offset:end])
		if n<0 || n>end-offset { return fmt.Errorf("invalid private transport write count") }
		offset+=n
		if err!=nil { return fmt.Errorf("private dispatch interrupted after %d of %d bytes: %w",offset,len(data),err) }
		if offset<end { time.Sleep(5*time.Millisecond) }
	}
	return nil
}

func (s *Server) handleMachineProbe(req Request) Response {
	if req.FS!=nil { return Response{Error:"filesystem request requires filesystem-readonly action"} }
	if req.PayloadSize<0 || req.PayloadSize>MaxMachinePayload || req.TimeoutSec<1 || req.TimeoutSec>30 {
		return Response{Error:"machine probe requires size 0–65536 and timeout 1–30 seconds"}
	}
	id,err:=newFrameID()
	if err!=nil { return Response{Error:"machine operation ID unavailable"} }
	return s.runMachine(req,id,machineProbeProducer(req.PayloadSize))
}

// runMachine owns the exact session instance/generation for the entire
// private exchange and post-operation context verification. It is an
// internal primitive for future filesystem producers, not a generic RPC.
func (s *Server) runMachine(req Request,id,producer string) Response {
	return s.runMachineRounds(req,[]machineRound{{id:id,producer:producer}})
}

func (s *Server) runMachineRounds(req Request,rounds []machineRound) (response Response) {
	if len(rounds)==0 { return Response{Error:"no private rounds"} }
	id:=rounds[0].id
	s.mu.Lock()
	h:=s.handles[req.Name]
	if s.stopping || h==nil || h.managed==nil || h.state!=StateRunning || h.transportLost || h.pty==nil || h.screen!=nil {
		s.mu.Unlock(); return Response{Error:"machine operation requires a running guarded session"}
	}
	s.refreshManagedLocked(h,time.Now())
	m:=h.managed
	if h.agentBusy || h.agentPoisoned || h.privateMode || m.token=="" || len(m.stack)==0 || m.expiryReason!="" {
		s.mu.Unlock(); return Response{Error:"machine context busy, unbound, expired or uncertain"}
	}
	active:=m.stack[len(m.stack)-1]
	if req.FS!=nil && req.FS.ExpectedInstance!="" && (req.FS.ExpectedInstance!=m.instance || req.FS.ExpectedGeneration!=m.generation) { s.mu.Unlock(); return Response{Error:"CONTEXT_MISMATCH: session instance or generation changed"} }
	if req.Action=="machine-upload-probe" && req.ExpectedInstance!="" && (req.ExpectedInstance!=m.instance || req.ExpectedGeneration!=m.generation) { s.mu.Unlock(); return Response{Error:"CONTEXT_MISMATCH: session instance or generation changed"} }
	for _,round:=range rounds { if len(guardedShellFrame(round.id,machineCommand(round.id,round.producer),ShellGuard{Context:active.Token}))>3500 { s.mu.Unlock(); return Response{Error:"INVALID_REQUEST: machine command exceeds safe PTY line length"} } }
	if (req.ExpectHost!="" && req.ExpectHost!=active.Hostname) || (req.ExpectUser!="" && req.ExpectUser!=active.User) ||
		(req.ExpectContext!="" && req.ExpectContext!=active.Token) {
		s.mu.Unlock(); return Response{Error:"machine context expectation mismatch"}
	}
	count:=0
	for _,other:=range s.handles { if other.privateMode && other.agentBusy { count++ } }
	if count>=maxMachineOperations { s.mu.Unlock(); return Response{Error:"machine operation capacity reached"} }
	if !s.activeOperationCapacityLocked() || req.TimeoutSec>s.operationPolicy().MaxExecSeconds { resp:=s.denyPolicyLocked(h,"machine_capacity_or_deadline"); s.mu.Unlock(); return resp }
	event:="machine_operation"; if req.FS!=nil { event="filesystem_"+req.FS.Operation }; if req.Action=="machine-upload-probe" { event="machine_upload_probe" }
	if !s.admitAuditLocked(h,event) { s.mu.Unlock(); return Response{Error:"required admission audit unavailable"} }
	instance,generation:=m.instance,m.generation
	h.agentBusy=true
	h.privateMode=true
	p:=h.pty
	s.mu.Unlock()
	safe:=false
	private:=true
	defer func(){
		if recover()!=nil { safe=false; response=Response{Error:"machine operation failed; context uncertain"} }
		s.mu.Lock()
		defer s.mu.Unlock()
		h.privateFrame=nil
		h.agentBusy=false
		if safe && s.handles[h.name]==h && h.state==StateRunning && !h.transportLost && !childEnded(h.managed) && managedPromptReady(h.terminalTail,active.prompt) {
			h.privateMode=false
			s.auditLocked(h,"machine_operation","verified_return")
		} else {
			if safe { response=Response{Error:"machine context changed at release; session quarantined"} }
			h.agentPoisoned=true
			// Do not allow generic child-exit recovery to reopen a private
			// stream whose late bytes may still arrive.
			h.managed.uncertainReason="machine_uncertain"
			if private { h.privateMode=true }
			s.auditLocked(h,"machine_operation","uncertain")
		}
		s.refreshManagedLocked(h,time.Now())
	}()
	l:=transitionLease{s:s,h:h,p:p,name:h.name,deadline:time.Now().Add(time.Duration(req.TimeoutSec)*time.Second)}
	if err:=l.waitPrompt(active.prompt); err!=nil { return Response{Error:"machine prompt not observed; session quarantined"} }
	s.mu.Lock()
	if s.stopping || l.checkLocked()!=nil || childEnded(m) || expiredContext(m,time.Now(),false)!="" || m.expiryReason!="" ||
		m.instance!=instance || m.generation!=generation || m.token!=active.Token || !managedPromptReady(h.terminalTail,active.prompt) {
		s.mu.Unlock(); return Response{Error:"machine context changed before dispatch"}
	}
	touchContexts(m,time.Now())
	s.auditLocked(h,"machine_operation","started")
	s.mu.Unlock()
	guard:=ShellGuard{Context:active.Token}
	var result ShellResult
	var payload MachineResult
	var combined []byte
	for index,round:=range rounds {
		// Absolute privilege expiry is checked between rounds. No new
		// payload is dispatched once the authorization has expired.
		s.mu.Lock()
		expired:=expiredContext(m,time.Now(),true)!=""
		s.mu.Unlock()
		if expired { return Response{Error:"machine privilege expired between rounds; session quarantined"} }
		var err error
		result,err=s.privateRound(l,round.id,machineCommand(round.id,round.producer),guard,active.prompt,maxMachineFrame)
		if err!=nil { return Response{Error:fmt.Sprintf("machine round %d/%d: %v; session quarantined",index+1,len(rounds),err)} }
		if result.GuardRejected { return Response{Error:"machine context verification failed; session quarantined"} }
		if result.ExitCode!=0 { break }
		payload,err=decodeMachine(round.id,result)
		if err!=nil { return Response{Error:"machine payload integrity failure; session quarantined"} }
		if round.verifyUpload {
			if !bytes.Equal(payload.Data,round.expected) { return Response{Error:"upload round trip integrity failure; session quarantined"} }
			combined=append(combined,payload.Data...)
		}
	}
	// Verify the same shell even after a producer failure; the private mode
	// also covers the probe and its echoed context token.
	probeID,err:=newFrameID()
	if err!=nil { return Response{Error:"machine verification unavailable"} }
	probe,err:=s.privateRound(l,probeID,ContextProbe,guard,active.prompt,4096)
	if err!=nil || probe.GuardRejected || probe.ExitCode!=0 || probe.OutputTruncated || strings.TrimSpace(probe.Output)!=active.Token {
		return Response{Error:"machine return could not be verified; session quarantined"}
	}
	s.mu.Lock()
	verified:=l.checkLocked()==nil && !s.stopping && !childEnded(m) && m.instance==instance && m.generation==generation &&
		m.token==active.Token && managedPromptReady(h.terminalTail,active.prompt)
	if verified { touchContexts(m,time.Now()) }
	s.mu.Unlock()
	if !verified { return Response{Error:"machine context changed; session quarantined"} }
	if result.ExitCode!=0 {
		safe=true
		return Response{Error:fmt.Sprintf("machine producer failed (exit %d); no payload returned",result.ExitCode)}
	}
	if req.Action=="machine-upload-probe" {
		digest:=sha256.Sum256(combined)
		payload=MachineResult{OperationID:id,Size:len(combined),SHA256:hex.EncodeToString(digest[:]),Data:combined}
	}
	payload.InstanceID=instance
	payload.ContextGeneration=generation
	safe=true
	return Response{Success:true,Data:payload}
}

func (c *Client) MachineProbe(name string,size,timeout int,guard ShellGuard) (MachineResult,error) {
	r,err:=decodeTask[MachineResult](c.send(Request{Action:"machine-probe",Name:name,PayloadSize:size,TimeoutSec:timeout,
		ExpectHost:guard.Host,ExpectUser:guard.User,ExpectContext:guard.Context}))
	if err!=nil { return MachineResult{},err }
	digest:=sha256.Sum256(r.Data)
	if r.Size!=size || r.Size!=len(r.Data) || r.SHA256!=hex.EncodeToString(digest[:]) || !taskIDPattern.MatchString(r.OperationID) ||
		r.InstanceID=="" || r.ContextGeneration<1 {
		return MachineResult{},fmt.Errorf("machine response integrity verification failed")
	}
	// Probe fixture is also independently known by the client.
	want:=make([]byte,size)
	copy(want,[]byte(machineFixture))
	if !bytes.Equal(want,r.Data) { return MachineResult{},fmt.Errorf("machine probe fixture mismatch") }
	return r,nil
}
