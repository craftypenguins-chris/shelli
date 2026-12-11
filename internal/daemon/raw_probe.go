package daemon

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type RawProbeResult struct {
	MachineResult
	TerminalRestored bool `json:"terminal_restored"`
	Backend string `json:"backend"`
	Operation string `json:"operation,omitempty"`
	Cancelled bool `json:"cancelled,omitempty"`
	LiveCancelled bool `json:"live_cancelled,omitempty"`
}

func rawHelperCommand(id string,size,timeout int) string {
	return machineHelperCommand(rawProbeHelper,id,size,timeout)
}

func machineHelperCommand(source,id string,size,timeout int,extra ...string) string {
	var buf bytes.Buffer
	z,_:=zlib.NewWriterLevel(&buf,zlib.BestCompression)
	_,_=z.Write([]byte(source))
	_ = z.Close()
	d:=sha256.Sum256([]byte(source))
	code:="import zlib,base64,hashlib;s=zlib.decompress(base64.b64decode('"+base64.StdEncoding.EncodeToString(buf.Bytes())+"'));assert hashlib.sha256(s).hexdigest()=='"+hex.EncodeToString(d[:])+"';exec(s)"
	cmd:="command python3 -I -S -u -c "+bashQuote(code)+" "+bashQuote(id)+" "+strconv.Itoa(size)+" "+strconv.Itoa(timeout)
	for _,arg:=range extra { cmd+=" "+bashQuote(arg) }
	return cmd+" 2>/dev/null"
}

// Guarded transport lease. Diagnostic probes require a disposable session;
// the explicitly selected filesystem backend accepts only validated read-only
// operations and daemon-generated, digest-pinned producers. An uncertain
// armored operation fails closed and stops its owned local launcher.
func (s *Server) handleRawProbe(req Request) (response Response) {
	stream:=req.Action=="machine-stream-probe"
	filesystem:=req.Action=="filesystem-stream-readonly"
	var producer string
	if filesystem {
		if req.FS==nil || req.FS.Backend!=FSBackendArmored || req.WriteFS!=nil || len(req.Upload)!=0 || req.PayloadSize!=0 || req.Command!="" || req.Mode!="" || req.StreamCancelAfter!=nil {
			return Response{Error:"INVALID_REQUEST: armored read-only filesystem request required"}
		}
		var err error
		producer,err=fsProducer(*req.FS)
		if err!=nil { return Response{Error:err.Error()} }
		if len(producer)==0 || len(producer)>16384 { return Response{Error:"INVALID_REQUEST: filesystem producer exceeds armored request limit"} }
		req.ExpectedInstance,req.ExpectedGeneration=req.FS.ExpectedInstance,req.FS.ExpectedGeneration
	}
	if req.TimeoutSec<1 || req.TimeoutSec>30 || !validMachinePin(req.ExpectedInstance,req.ExpectedGeneration) ||
		(!filesystem && (!req.Force || req.FS!=nil || req.WriteFS!=nil ||
			(!stream && (len(req.Upload)!=0 || req.PayloadSize<0 || req.PayloadSize>MaxRawProbe)) ||
			(stream && (len(req.Upload)>MaxStreamProbe || req.PayloadSize!=0)))) {
		return Response{Error:"INVALID_REQUEST: raw probe requires disposable-session acknowledgement, size 0–65536, timeout 1–30 and paired context pins"}
	}
	id,err:=newFrameID()
	if err!=nil { return Response{Error:"operation ID unavailable"} }
	var probePacket,closePacket []byte
	data:=req.Upload
	plan:=streamPlan{mode:streamEchoMode,cancelAfter:-1}
	if stream {
		if req.Mode!="" { plan.mode=req.Mode }
		if req.StreamCancelAfter!=nil { plan.cancelAfter=*req.StreamCancelAfter; if plan.cancelAfter<0 { return Response{Error:"INVALID_REQUEST: negative cancellation boundary"} } }
		if err:=plan.validate(len(data)); err!=nil { return Response{Error:err.Error()} }
	} else if req.StreamCancelAfter!=nil || req.Mode!="" { return Response{Error:"INVALID_REQUEST: stream options on raw probe"} }
	backend,event,source:="armored-pty-v2","stream_probe",streamProbeHelper
	if filesystem {
		backend,event,source=FSBackendArmored,"filesystem_stream_read",filesystemStreamHelper
		data=[]byte(producer)
		probePacket=streamPacket(id,'P',1,data)
	} else if !stream {
		backend,event,source="raw-pty-v1","raw_probe",rawProbeHelper
		data=rawFixture(req.PayloadSize)
		probePacket,closePacket,err=rawProbePackets(id,req.PayloadSize)
		if err!=nil { return Response{Error:err.Error()} }
	}
	s.mu.Lock()
	h:=s.handles[req.Name]
	if s.stopping || h==nil || h.managed==nil || h.state!=StateRunning || h.transportLost || h.pty==nil || h.screen!=nil {
		s.mu.Unlock(); return Response{Error:"NOT_READY: running guarded session required"}
	}
	s.refreshManagedLocked(h,time.Now())
	m:=h.managed
	if h.agentBusy || h.agentPoisoned || h.privateMode || m.token=="" || len(m.stack)==0 || m.expiryReason!="" {
		s.mu.Unlock(); return Response{Error:"NOT_READY: idle healthy bound context required"}
	}
	active:=m.stack[len(m.stack)-1]
	instance,generation:=m.instance,m.generation
	if (req.ExpectedInstance!="" && (req.ExpectedInstance!=instance || req.ExpectedGeneration!=generation)) ||
		(req.ExpectHost!="" && req.ExpectHost!=active.Hostname) ||
		(req.ExpectUser!="" && req.ExpectUser!=active.User) ||
		(req.ExpectContext!="" && req.ExpectContext!=active.Token) {
		s.mu.Unlock(); return Response{Error:"CONTEXT_MISMATCH"}
	}
	guard:=ShellGuard{Context:active.Token}
	worker:=machineHelperCommand(source,id,len(data),req.TimeoutSec)
	if stream { worker=streamFailureGate(machineHelperCommand(source,id,len(data),req.TimeoutSec,plan.mode),id) }
	if filesystem {
		d:=sha256.Sum256(data)
		worker=streamFailureGate(machineHelperCommand(source,id,len(data),req.TimeoutSec,hex.EncodeToString(d[:])),id)
	}
	wire:=guardedShellFrame(id,worker,guard)
	if len(wire)>3500 { s.mu.Unlock(); return Response{Error:"INVALID_REQUEST: raw bootstrap exceeds physical command limit"} }
	count:=0
	for _,other:=range s.handles { if other.privateMode && other.agentBusy { count++ } }
	if count>=maxMachineOperations || !s.activeOperationCapacityLocked() || req.TimeoutSec>s.operationPolicy().MaxExecSeconds {
		resp:=s.denyPolicyLocked(h,"machine_capacity_or_deadline"); s.mu.Unlock(); return resp
	}
	if !s.admitAuditLocked(h,event) { s.mu.Unlock(); return Response{Error:"required admission audit unavailable"} }
	h.agentBusy=true; h.privateMode=true
	l:=transitionLease{s:s,h:h,p:h.pty,name:h.name,deadline:time.Now().Add(time.Duration(req.TimeoutSec)*time.Second)}
	var record *streamRecord
	if stream {
		record=&streamRecord{status:StreamStatus{OperationID:id,Session:h.name,InstanceID:instance,ContextGeneration:generation,Operation:plan.mode,State:"starting",TotalBytes:len(data),StartedAt:time.Now()},token:active.Token,deadline:l.deadline}
		h.streamRecord=record
	}
	s.mu.Unlock()
	safe:=false
	liveCancelled:=false
	accepted:=data
	uncertain:=func(reason string) Response {
		if filesystem { return Response{Error:"RAW_TRANSPORT_UNCERTAIN: "+reason+"; session quarantined; local launcher stop requested if still running; recreate session; no retry"} }
		return Response{Error:"RAW_TRANSPORT_UNCERTAIN: "+reason+"; session quarantined; destroy/recreate disposable session; no retry"}
	}
	defer func(){
		if recover()!=nil { safe=false; response=uncertain("internal protocol failure") }
		s.mu.Lock(); defer s.mu.Unlock()
		h.rawCapture=nil; h.privateFrame=nil; h.agentBusy=false
		if safe && l.checkLocked()==nil && !s.stopping && !childEnded(m) && m.instance==instance && m.generation==generation && m.token==active.Token && managedPromptReady(h.terminalTail,active.prompt) {
			h.privateMode=false
			if record!=nil {
				record.status.State="failed"
				if response.Success {
					record.status.TerminalRestored=true
					record.status.State="completed"
					if liveCancelled || plan.cancelAfter>=0 { record.status.State="cancelled" }
				}
			}
			s.auditLocked(h,event,"verified_return")
		} else {
			if safe { response=uncertain("context changed at release") }
			h.agentPoisoned=true
			m.uncertainReason="raw_transport_uncertain"
			s.auditLocked(h,event,"uncertain")
			if record!=nil { record.status.State="uncertain" }
			if record!=nil || filesystem {
				// Explicit armored backend is fail-stop. Close only the
				// owned launcher; never send recovery input or remote signals.
				if s.handles[h.name]==h && h.state==StateRunning {
					if record!=nil { record.status.LauncherStopRequested=true }
					if err:=s.stopSessionLocked(h,"stream_transport_uncertain"); err!=nil {
						s.auditLocked(h,event,"local_stop_metadata_failed")
					}
				}
			}
		}
		if record!=nil {
			finished:=time.Now()
			record.status.FinishedAt=&finished
			record.token=""
		}
		s.refreshManagedLocked(h,time.Now())
	}()
	if l.waitPrompt(active.prompt)!=nil { return uncertain("initial prompt unavailable") }
	s.mu.Lock()
	ready:=l.checkLocked()==nil && !s.stopping && !childEnded(m) && expiredContext(m,time.Now(),false)=="" && m.token==active.Token
	if ready { touchContexts(m,time.Now()) }
	s.mu.Unlock()
	if !ready { return uncertain("context changed before dispatch") }
	// Normal private commands remain bounded; record terminal settings
	// from Bash with Readline suspended, not from its editing prompt.
	settings:=func(producer string)(MachineResult,error){
		rid,e:=newFrameID(); if e!=nil { return MachineResult{},e }
		out,e:=s.privateRound(l,rid,machineCommand(rid,producer),guard,active.prompt,4096)
		if e!=nil { return MachineResult{},e }
		return decodeMachine(rid,out)
	}
	verifyContext:=func()bool{
		rid,e:=newFrameID(); if e!=nil { return false }
		out,e:=s.privateRound(l,rid,ContextProbe,guard,active.prompt,4096)
		return e==nil && !out.GuardRejected && out.ExitCode==0 && !out.OutputTruncated && strings.TrimSpace(out.Output)==active.Token
	}
	before,e:=settings("if command python3 -I -S -c "+bashQuote("import tty,termios,signal,struct,hashlib,zlib,base64")+" >/dev/null 2>&1; then command stty -g; else builtin printf UNSUPPORTED; fi")
	if e!=nil { return uncertain("capability/settings probe failed") }
	if string(before.Data)=="UNSUPPORTED" {
		if !verifyContext() { return uncertain("unsupported context return not verified") }
		safe=true
		return Response{Error:"UNSUPPORTED: Python 3 raw helper unavailable"}
	}
	if len(before.Data)==0 || len(before.Data)>1024 { return uncertain("invalid terminal settings") }
	cap:=newRawProbeCapture(id,len(data))
	if stream { cap=newPlannedStreamCapture(id,data,plan) }
	if filesystem { cap=newFilesystemStreamCapture(id) }
	s.mu.Lock()
	if l.checkLocked()!=nil || s.stopping || childEnded(m) || expiredContext(m,time.Now(),true)!="" || !managedPromptReady(h.terminalTail,active.prompt) {
		s.mu.Unlock(); return uncertain("raw bootstrap context lost")
	}
	h.rawCapture=cap
	h.privateFrame=cap.finish
	h.terminalTail=""
	s.mu.Unlock()
	if e=s.writePrivateLine(l,cap.finish,wire); e!=nil { return uncertain("bootstrap dispatch failed") }

	wait:=func(n int,finish bool)error{
		for {
			s.mu.Lock()
			e:=l.checkLocked()
			if e==nil && (s.stopping || childEnded(m)) { e=fmt.Errorf("context lost") }
			if e==nil { e=cap.err }
			if e!=nil { s.mu.Unlock(); return e }
			ok:=cap.count==n
			if finish { ok=ok && cap.finish.done && managedPromptReady(h.terminalTail,active.prompt) }
			if cap.count>n { s.mu.Unlock(); return fmt.Errorf("unexpected raw response") }
			s.mu.Unlock()
			if ok { return nil }
			time.Sleep(10*time.Millisecond)
		}
	}
	send:=func(packet []byte,phase int)error{
		return sendPrivateLine(packet,func(data []byte)(int,error){
			s.mu.Lock(); defer s.mu.Unlock()
			if e:=l.checkLocked(); e!=nil { return 0,e }
			if s.stopping || childEnded(m) || h.rawCapture!=cap || cap.err!=nil || cap.count!=phase || expiredContext(m,time.Now(),true)!="" {
				return 0,fmt.Errorf("raw dispatch context lost")
			}
			return writePrivateChunk(l.p.File(),data)
		})
	}
	if e=wait(1,false); e!=nil { return uncertain("READY: "+e.Error()) }
	phase:=1
	if filesystem {
		if e=send(probePacket,phase); e!=nil { return uncertain("filesystem request: "+e.Error()) }
		phase++
		if e=wait(phase,false); e!=nil { return uncertain("filesystem response: "+e.Error()) }
		s.mu.Lock()
		d:=sha256.Sum256(cap.echo)
		s.mu.Unlock()
		closePacket=streamPacket(id,'Q',phase,d[:])
	} else if stream {
		limit:=plan.accepted(data)
		offset:=0
		for _,chunk:=range streamChunks(limit) {
			s.mu.Lock()
			record.status.State="transferring"
			cancel:=record.status.CancelRequested
			s.mu.Unlock()
			if cancel { break }
			// This packet has been admitted. A concurrent cancel latches
			// but never interrupts an in-flight packet.
			if e=send(streamPacket(id,'P',phase,chunk),phase); e!=nil { return uncertain("stream dispatch: "+e.Error()) }
			phase++
			if e=wait(phase,false); e!=nil { return uncertain("stream response: "+e.Error()) }
			offset+=len(chunk)
			s.mu.Lock()
			record.status.AcknowledgedBytes=offset
			record.status.AcknowledgedPackets=phase-1
			s.mu.Unlock()
		}
		accepted=data[:offset]
		digest:=sha256.Sum256(accepted)
		s.mu.Lock()
		liveCancelled=record.status.CancelRequested
		record.status.State="closing"
		kind,_:=plan.closeKinds()
		if liveCancelled {
			kind='C'
			if err:=cap.replaceStreamClose(phase,digest[:]); err!=nil {
				s.mu.Unlock()
				return uncertain("invalid cancellation boundary")
			}
		}
		s.mu.Unlock()
		closePacket=streamPacket(id,kind,phase,digest[:])
	} else {
		if e=send(probePacket,phase); e!=nil { return uncertain("PROBE: "+e.Error()) }
		phase++
		if e=wait(phase,false); e!=nil { return uncertain("ECHO: "+e.Error()) }
	}
	if e=send(closePacket,phase); e!=nil { return uncertain("CLOSE: "+e.Error()) }
	if e=wait(phase+1,true); e!=nil { return uncertain("ACK/return: "+e.Error()) }
	s.mu.Lock()
	out:=cap.finish.result()
	echo:=append([]byte(nil),cap.echo...)
	h.rawCapture=nil; h.privateFrame=nil
	if record!=nil { record.status.State="verifying" }
	s.mu.Unlock()
	wantEcho:=accepted
	if stream && plan.mode==streamHashMode { wantEcho=nil }
	if out.GuardRejected || out.ExitCode!=0 || out.OutputTruncated || out.Output!="" || (!filesystem && !bytes.Equal(echo,wantEcho)) { return uncertain("invalid final receipt") }
	after,e:=settings("command stty -g")
	if e!=nil || !bytes.Equal(before.Data,after.Data) || !verifyContext() { return uncertain("terminal restoration or shell identity not verified") }
	s.mu.Lock()
	touchContexts(m,time.Now())
	s.mu.Unlock()
	d:=sha256.Sum256(accepted)
	safe=true
	if filesystem {
		d:=sha256.Sum256(echo)
		result:=MachineResult{OperationID:id,InstanceID:instance,ContextGeneration:generation,Size:len(echo),SHA256:hex.EncodeToString(d[:]),Data:echo}
		if _,err:=decodeFS(*req.FS,result); err!=nil { return Response{Error:err.Error()} }
		return Response{Success:true,Data:result}
	}
	op:=""; cancelled:=false
	if stream { op=plan.mode; cancelled=plan.cancelAfter>=0 || liveCancelled }
	return Response{Success:true,Data:RawProbeResult{MachineResult:MachineResult{OperationID:id,InstanceID:instance,ContextGeneration:generation,Size:len(accepted),SHA256:hex.EncodeToString(d[:]),Data:echo},TerminalRestored:true,Backend:backend,Operation:op,Cancelled:cancelled,LiveCancelled:liveCancelled}}
}

func (c *Client) RawProbe(name string,size,timeout int,guard ShellGuard,instance string,generation int)(RawProbeResult,error) {
	if size<0 || size>MaxRawProbe || timeout<1 || timeout>30 || !validMachinePin(instance,generation) { return RawProbeResult{},fmt.Errorf("INVALID_REQUEST: raw probe limits or pins") }
	r,e:=decodeTask[RawProbeResult](c.send(Request{Action:"machine-raw-probe",Name:name,Force:true,PayloadSize:size,TimeoutSec:timeout,ExpectHost:guard.Host,ExpectUser:guard.User,ExpectContext:guard.Context,ExpectedInstance:instance,ExpectedGeneration:generation}))
	if e!=nil { return RawProbeResult{},e }
	d:=sha256.Sum256(rawFixture(size))
	if r.Backend!="raw-pty-v1" || !r.TerminalRestored || r.Size!=size || !bytes.Equal(r.Data,rawFixture(size)) || r.SHA256!=hex.EncodeToString(d[:]) || !taskIDPattern.MatchString(r.OperationID) || !taskIDPattern.MatchString(r.InstanceID) || r.ContextGeneration<1 || (instance!="" && (r.InstanceID!=instance || r.ContextGeneration!=generation)) { return RawProbeResult{},fmt.Errorf("INTEGRITY: raw probe response mismatch") }
	return r,nil
}


// StreamProbe tests a relay-safe multi-packet exchange. It is bounded and
// diagnostic-only; no remote path, file write or arbitrary code is accepted.
func (c *Client) StreamProbe(name string,data []byte,timeout int,guard ShellGuard,instance string,generation int)(RawProbeResult,error) {
	return c.StreamProbeWithOptions(name,data,timeout,guard,instance,generation,streamEchoMode,nil)
}

// cancelAfter is a planned cancellation at a verified packet boundary,
// not asynchronous interruption of a running operation.
func (c *Client) StreamProbeWithOptions(name string,data []byte,timeout int,guard ShellGuard,instance string,generation int,mode string,cancelAfter *int)(RawProbeResult,error) {
	if len(data)>MaxStreamProbe || timeout<1 || timeout>30 || !validMachinePin(instance,generation) { return RawProbeResult{},fmt.Errorf("INVALID_REQUEST: stream probe limits or pins") }
	plan:=streamPlan{mode:mode,cancelAfter:-1}
	if cancelAfter!=nil { if *cancelAfter<0 { return RawProbeResult{},fmt.Errorf("INVALID_REQUEST: negative cancellation boundary") }; plan.cancelAfter=*cancelAfter }
	if err:=plan.validate(len(data)); err!=nil { return RawProbeResult{},err }
	r,e:=decodeTask[RawProbeResult](c.send(Request{Action:"machine-stream-probe",Name:name,Force:true,Upload:data,TimeoutSec:timeout,ExpectHost:guard.Host,ExpectUser:guard.User,ExpectContext:guard.Context,ExpectedInstance:instance,ExpectedGeneration:generation,Mode:mode,StreamCancelAfter:cancelAfter}))
	if e!=nil { return RawProbeResult{},e }
	accepted:=plan.accepted(data)
	if r.LiveCancelled {
		if !r.Cancelled || r.Size<0 || r.Size>len(accepted) || (r.Size!=len(accepted) && r.Size%streamChunk!=0) { return RawProbeResult{},fmt.Errorf("INTEGRITY: invalid live cancellation boundary") }
		accepted=accepted[:r.Size]
	}
	wantEcho:=accepted
	if mode==streamHashMode { wantEcho=nil }
	d:=sha256.Sum256(accepted)
	if r.Backend!="armored-pty-v2" || !r.TerminalRestored || r.Operation!=mode || r.Cancelled!=(cancelAfter!=nil || r.LiveCancelled) || r.Size!=len(accepted) || !bytes.Equal(r.Data,wantEcho) || r.SHA256!=hex.EncodeToString(d[:]) || !taskIDPattern.MatchString(r.OperationID) || !taskIDPattern.MatchString(r.InstanceID) || r.ContextGeneration<1 || (instance!="" && (r.InstanceID!=instance || r.ContextGeneration!=generation)) { return RawProbeResult{},fmt.Errorf("INTEGRITY: stream probe response mismatch") }
	return r,nil
}
