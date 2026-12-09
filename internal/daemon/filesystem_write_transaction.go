package daemon

import (
	"encoding/base64"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var fsStageIdentity=regexp.MustCompile("^OK:([0-9]{1,20}:[0-9]{1,20}):([0-9]{1,20}:[0-9]{1,20})$")
var errArmoredWriteNotAdmitted=errors.New("WRITE_AUTHORIZATION_LOST")

func fsWriteTimeoutLimit(backend string) int {
	if backend==FSBackendArmored { return 120 }
	return 30
}

func (s *Server) handleFilesystemWrite(req Request) (response Response) {
	if req.WriteFS==nil || req.TimeoutSec<1 || req.ExpectedInstance=="" || !validMachinePin(req.ExpectedInstance,req.ExpectedGeneration) || req.ExpectContext=="" { return Response{Error:"INVALID_REQUEST: write requires exact context pins and positive timeout"} }
	r:=*req.WriteFS
	if err:=r.validate(); err!=nil { return Response{Error:err.Error()} }
	armored:=r.Backend==FSBackendArmored
	if req.TimeoutSec>fsWriteTimeoutLimit(r.Backend) { return Response{Error:"INVALID_REQUEST: write timeout exceeds backend limit"} }
	if armored!=(req.Action=="filesystem-stream-write") { return Response{Error:"INVALID_REQUEST: write backend/action mismatch"} }
	backend:=FSBackendInline
	chunkSize:=fsWriteChunk
	if armored { backend=FSBackendArmored; chunkSize=fsArmoredWriteChunk }
	id,err:=newFrameID()
	if err!=nil { return Response{Error:"operation ID unavailable"} }
	stagePath:=path.Join(path.Dir(string(r.Path)),".shelli-stage-"+id)
	unknown:=func(reason string)Response { return Response{Error:fmt.Sprintf("OUTCOME_UNKNOWN: %s; operation %s; possible stage %q; inspect destination and stage in original context; do not retry",reason,id,stagePath)} }
	s.mu.Lock()
	h:=s.handles[req.Name]
	if h==nil || h.managed==nil || h.state!=StateRunning || h.transportLost || h.pty==nil || s.stopping { s.mu.Unlock(); return Response{Error:"NOT_READY"} }
	s.refreshManagedLocked(h,time.Now())
	m:=h.managed
	if m.instance!=req.ExpectedInstance || m.generation!=req.ExpectedGeneration || m.token!=req.ExpectContext ||
		(req.ExpectHost!="" && req.ExpectHost!=managedStatus(h).Hostname) || (req.ExpectUser!="" && req.ExpectUser!=managedStatus(h).User) {
		s.mu.Unlock(); return Response{Error:"CONTEXT_MISMATCH"}
	}
	if !s.operationPolicy().AllowFilesystemWrites || !filesystemGrantActive(h,time.Now()) {
		resp:=s.denyPolicyLocked(h,"filesystem_write_grant_required"); s.mu.Unlock(); return resp
	}
	if h.agentBusy || h.agentPoisoned || h.privateMode || h.screen!=nil || len(m.stack)==0 || s.filesystemWriter || !s.activeOperationCapacityLocked() || req.TimeoutSec>s.operationPolicy().MaxExecSeconds {
		s.mu.Unlock(); return Response{Error:"BUSY_OR_POLICY_LIMIT"}
	}
	count:=0
	for _,other:=range s.handles { if other.privateMode && other.agentBusy { count++ } }
	if count>=maxMachineOperations { s.mu.Unlock(); return Response{Error:"BUSY: private operation capacity reached"} }
	active:=m.stack[len(m.stack)-1]
	guard:=ShellGuard{Context:active.Token}
	mode:="replace"; if r.Create { mode="create" }
	hash:=fsWriteHash(r.Data)
	prefix:=fmt.Sprintf("%s:%d:%d:",m.instance,m.generation,len(r.Path))
	// Preflight with worst-case numeric device/inode identities, before any
	// remote side effect. Paths and code are daemon-built single lines.
	worst:=strings.Repeat("9",20)+":"+strings.Repeat("9",20)
	stage:=fsWriteProducer(fsWriteStage,fsWriteArgs(r,id,"-","-",mode)...)
	commit:=func(pp,sp string)string { return fsWriteProducer(fsWriteCommitSource(r.Create),fsWriteArgs(r,id,pp,sp,hash,strconv.Itoa(len(r.Data)),mode,prefix,r.ExpectedVersion,r.ExpectedSHA256)...)}
	appendChunk:=func(pp,sp string,offset int,chunk []byte)string { return fsWriteProducer(fsWriteAppendSource(armored),fsWriteArgs(r,id,pp,sp,base64.StdEncoding.EncodeToString(chunk),strconv.Itoa(offset))...)}
	cleanup:=func(pp,sp string)string { return fsWriteProducer(fsWriteCleanup,fsWriteArgs(r,id,pp,sp)...)}
	var manifest []byte
	var transactionWire string
	if armored {
		manifest,err=filesystemWriteManifest(r,id,prefix,mode,hash)
		if err==nil { transactionWire,err=filesystemTransactionWire(id,manifest,req.TimeoutSec,guard) }
		if err!=nil { s.mu.Unlock(); return Response{Error:"INVALID_REQUEST: "+err.Error()} }
	}
	if !armored {
	for _,frame:=range []struct{name,producer string}{
		{"stage",stage},{"commit",commit(worst,worst)},{"cleanup",cleanup(worst,worst)},
		{"append",appendChunk(worst,worst,4096,make([]byte,chunkSize))},
	} {
		n:=len(guardedShellFrame(id,machineCommand(id,frame.producer),guard))
		if n>3500 {
			s.mu.Unlock()
			return Response{Error:fmt.Sprintf("INVALID_REQUEST: write %s exceeds private frame limit (%d/3500 bytes)",frame.name,n)}
		}
	}
	}
	if !s.admitAuditLocked(h,"filesystem_write") { s.mu.Unlock(); return Response{Error:"required admission audit unavailable"} }
	h.agentBusy=true; h.privateMode=true; s.filesystemWriter=true
	l:=transitionLease{s:s,h:h,p:h.pty,name:h.name,deadline:time.Now().Add(time.Duration(req.TimeoutSec)*time.Second)}
	s.mu.Unlock()
	safe:=false
	defer func(){
		if recover()!=nil { safe=false; response=unknown("internal write failure") }
		s.mu.Lock(); defer s.mu.Unlock()
		s.filesystemWriter=false; h.agentBusy=false; h.privateFrame=nil; h.rawCapture=nil
		if safe && s.handles[h.name]==h && h.state==StateRunning && !h.transportLost && !childEnded(m) && managedPromptReady(h.terminalTail,active.prompt) {
			h.privateMode=false
			s.auditLocked(h,"filesystem_write","verified_return")
		} else {
			if safe { response=unknown("context changed at release") }
			h.agentPoisoned=true; m.uncertainReason="filesystem_write_uncertain"
			s.auditLocked(h,"filesystem_write","uncertain")
			if armored && s.handles[h.name]==h && h.state==StateRunning {
				if err:=s.stopSessionLocked(h,"filesystem_write_transport_uncertain"); err!=nil { s.auditLocked(h,"filesystem_write","local_stop_metadata_failed") }
			}
		}
		s.refreshManagedLocked(h,time.Now())
	}()
	if err:=l.waitPrompt(active.prompt); err!=nil { return unknown("prompt unavailable before dispatch") }
	var transaction *filesystemTransaction
	round:=func(producer string,mutation bool,op byte,chunk ...[]byte)(string,error){
		rid,e:=newFrameID(); if e!=nil { return "",e }
		ll:=l
		ll.requireWriteGrant=mutation
		s.mu.Lock()
		allowed:=l.checkLocked()==nil && !s.stopping && !childEnded(m) && m.instance==req.ExpectedInstance && m.generation==req.ExpectedGeneration && m.token==active.Token && expiredContext(m,time.Now(),true)==""
		grantOK:=!mutation || (s.operationPolicy().AllowFilesystemWrites && filesystemGrantActive(h,time.Now()))
		s.mu.Unlock()
		if !allowed { return "",fmt.Errorf("authorization or context no longer valid") }
		if !grantOK {
			if transaction!=nil { return "",errArmoredWriteNotAdmitted }
			return "",fmt.Errorf("authorization or context no longer valid")
		}
		if transaction!=nil {
		var data []byte
		if len(chunk)>0 { data=chunk[0] }
		return transaction.step(op,data)
	}
		out,e:=s.privateRound(ll,rid,machineCommand(rid,producer),guard,active.prompt,maxMachineFrame)
		if e!=nil || out.GuardRejected || out.ExitCode!=0 { return "",fmt.Errorf("private write round not verified") }
		v,e:=decodeMachine(rid,out)
		if e!=nil { return "",e }
		return string(v.Data),nil
	}
	verify:=func()bool {
		if transaction!=nil {
			if transaction.close()!=nil { return false }
			transaction=nil
		}
		rid,e:=newFrameID(); if e!=nil { return false }
		out,e:=s.privateRound(l,rid,ContextProbe,guard,active.prompt,4096)
		if e!=nil || out.GuardRejected || out.ExitCode!=0 || out.OutputTruncated || strings.TrimSpace(out.Output)!=active.Token { return false }
		s.mu.Lock(); defer s.mu.Unlock()
		ok:=l.checkLocked()==nil && !s.stopping && !childEnded(m) && m.instance==req.ExpectedInstance && m.generation==req.ExpectedGeneration && m.token==active.Token
		if ok { touchContexts(m,time.Now()) }
		return ok
	}
	// Only fixed, known pre-publication error codes are accepted. Never
	// expose remote stdout/stderr as a diagnostic or infer success.
	known:=func(v string)bool {
		switch v { case "ERR:UNSUPPORTED","ERR:PARENT_UNAVAILABLE","ERR:PARENT_CHANGED","ERR:STAGE_CHANGED","ERR:TOO_LARGE","ERR:UNSUPPORTED_FILESYSTEM","ERR:CONFLICT","ERR:STAGE_CREATE_FAILED","ERR:STAGE_WRITE_FAILED","ERR:UNSUPPORTED_METADATA": return true }
		return false
	}
	imports:="import os,sys,base64,zlib,stat,hashlib,subprocess; "
	if armored { imports+="import tty,termios,signal; " }
	v,e:=round("command python3 -c "+bashQuote(imports+"assert hasattr(os,'listxattr'); print('OK',end='')")+" || builtin printf 'ERR:UNSUPPORTED'",false,0)
	if e!=nil { return unknown("write capability probe not verified") }
	if v=="ERR:UNSUPPORTED" {
		if !verify() { return unknown("write capability return not verified") }; safe=true; return Response{Error:"UNSUPPORTED: Python 3 write backend unavailable"}
	}
	if v!="OK" { return unknown("unexpected write capability response") }
	if armored {
		transaction,e=startFilesystemTransaction(l,guard,active.prompt,id,transactionWire,manifest)
		if e!=nil { return unknown("persistent transaction bootstrap not verified") }
	}
	v,e=round(stage,true,'S')
	if errors.Is(e,errArmoredWriteNotAdmitted) {
		if !verify() { return unknown("authorization rejection context not verified") }
		safe=true
		return Response{Error:"WRITE_AUTHORIZATION_LOST"}
	}
	if e!=nil { return unknown("stage creation not verified") }
	if known(v) {
		if !verify() { return unknown("stage rejection context not verified") }
		safe=true
		return Response{Error:strings.TrimPrefix(v,"ERR:")}
	}
	pins:=fsStageIdentity.FindStringSubmatch(v)
	if len(pins)!=3 { return unknown("stage identity unavailable") }
	pp,sp:=pins[1],pins[2]
	reject:=func(reason string)Response {
		v,e:=round(cleanup(pp,sp),false,'D')
		if e!=nil || v!="OK" || !verify() { return unknown("stage cleanup not verified") }
		safe=true
		return Response{Error:reason}
	}
	for offset:=0;offset<len(r.Data); {
		end:=min(offset+chunkSize,len(r.Data))
		producer:=""
		if !armored { producer=appendChunk(pp,sp,offset,r.Data[offset:end]) }
		v,e=round(producer,true,'W',r.Data[offset:end])
		if errors.Is(e,errArmoredWriteNotAdmitted) { return reject("WRITE_AUTHORIZATION_LOST") }
		if e!=nil { return unknown("stage append not verified") }
		if known(v) { return reject(strings.TrimPrefix(v,"ERR:")) }
		if v!="OK" { return unknown("unexpected stage response") }
		offset=end
	}
	s.mu.Lock()
	authorized:=filesystemGrantActive(h,time.Now()) && !s.stopping && s.admitAuditLocked(h,"filesystem_write_commit")
	s.mu.Unlock()
	if !authorized { return reject("WRITE_AUTHORIZATION_LOST") }
	v,e=round(commit(pp,sp),true,'C')
	if errors.Is(e,errArmoredWriteNotAdmitted) { return reject("WRITE_AUTHORIZATION_LOST") }
	if e!=nil { return unknown("publication not verified") }
	if known(v) { return reject(strings.TrimPrefix(v,"ERR:")) }
	if v!="OK:"+hash || !verify() { return unknown("publication or context return not verified") }
	safe=true
	return Response{Success:true,Data:FSWriteResult{Backend:backend,OperationID:id,InstanceID:req.ExpectedInstance,ContextGeneration:req.ExpectedGeneration,Size:len(r.Data),SHA256:hash,Created:r.Create}}
}

func (c *Client) FilesystemWrite(name string,r FSWriteRequest,timeout int,guard ShellGuard,instance string,generation int)(FSWriteResult,error) {
	if err:=r.validate(); err!=nil { return FSWriteResult{},err }
	if instance=="" || !validMachinePin(instance,generation) || guard.Context=="" || timeout<1 || timeout>fsWriteTimeoutLimit(r.Backend) { return FSWriteResult{},fmt.Errorf("INVALID_REQUEST: exact context pins and timeout required") }
	action:="filesystem-write"
	if r.Backend==FSBackendArmored { action="filesystem-stream-write" }
	resp,err:=c.send(Request{Action:action,Name:name,WriteFS:&r,TimeoutSec:timeout,ExpectedInstance:instance,ExpectedGeneration:generation,ExpectContext:guard.Context,ExpectHost:guard.Host,ExpectUser:guard.User})
	if err!=nil { return FSWriteResult{},fmt.Errorf("OUTCOME_UNKNOWN: daemon response unavailable; inspect original destination before any retry") }
	out,err:=decodeTask[FSWriteResult](resp,nil)
	if err!=nil { return FSWriteResult{},err }
	if (r.Backend==FSBackendArmored && out.Backend!=FSBackendArmored) || (r.Backend!=FSBackendArmored && out.Backend!="" && out.Backend!=FSBackendInline) || out.InstanceID!=instance || out.ContextGeneration!=generation || out.Size!=len(r.Data) || out.SHA256!=fsWriteHash(r.Data) || out.Created!=r.Create || !taskIDPattern.MatchString(out.OperationID) { return FSWriteResult{},fmt.Errorf("OUTCOME_UNKNOWN: invalid write receipt; inspect destination") }
	return out,nil
}
