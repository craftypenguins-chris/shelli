package daemon

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// Build the entire fixed read/checksum plan on the daemon. Compress
// repeated producer text, not file data. The helper independently pins
// the compressed manifest, with a bounded decoded size.
func filesystemDownloadManifest(req FSRequest,size int)([]byte,[]FSRequest,error) {
	if req.Backend!=FSBackendArmored || req.Operation!="stat" || req.validate()!=nil ||
		req.ExpectedInstance=="" || !validFSDigest(req.ExpectedVersion) || size<0 || size>MaxFSInlineFile {
		return nil,nil,fmt.Errorf("INVALID_REQUEST: pinned armored download required")
	}
	var parts []FSRequest
	for offset:=0;offset<size;offset+=MaxFSRead {
		r:=req
		r.Operation="read"
		r.Offset=int64(offset)
		r.Length=min(MaxFSRead,size-offset)
		parts=append(parts,r)
	}
	r:=req
	r.Operation="checksum"
	parts=append(parts,r)
	producers:=make([]string,0,len(parts))
	for _,part:=range parts {
		producer,e:=fsProducer(part)
		if e!=nil { return nil,nil,e }
		producers=append(producers,producer)
	}
	raw,e:=json.Marshal(producers)
	if e!=nil || len(raw)>131072 { return nil,nil,fmt.Errorf("INVALID_REQUEST: download manifest too large") }
	var buf bytes.Buffer
	w,e:=zlib.NewWriterLevel(&buf,zlib.BestCompression)
	if e!=nil { return nil,nil,e }
	if _,e=w.Write(raw); e!=nil { return nil,nil,e }
	if e=w.Close(); e!=nil { return nil,nil,e }
	if buf.Len()>maxFilesystemManifest { return nil,nil,fmt.Errorf("INVALID_REQUEST: compressed download manifest too large") }
	return buf.Bytes(),parts,nil
}

func (s *Server) handleFilesystemDownload(dec *json.Decoder, enc *json.Encoder, req Request)(response Response) {
	if req.FS==nil || req.TimeoutSec<1 || req.TimeoutSec>120 || req.WriteFS!=nil || len(req.Upload)!=0 ||
		req.Command!="" || req.Mode!="" || req.StreamCancelAfter!=nil {
		return Response{Error:"INVALID_REQUEST: bounded armored download required"}
	}
	r:=*req.FS
	manifest,parts,err:=filesystemDownloadManifest(r,req.PayloadSize)
	if err!=nil { return Response{Error:err.Error()} }
	id,err:=newFrameID()
	if err!=nil { return Response{Error:"operation ID unavailable"} }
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
	if r.ExpectedInstance!=instance || r.ExpectedGeneration!=generation ||
		(req.ExpectHost!="" && req.ExpectHost!=active.Hostname) ||
		(req.ExpectUser!="" && req.ExpectUser!=active.User) ||
		(req.ExpectContext!="" && req.ExpectContext!=active.Token) {
		s.mu.Unlock(); return Response{Error:"CONTEXT_MISMATCH"}
	}
	guard:=ShellGuard{Context:active.Token}
	wire,err:=filesystemManifestWire(filesystemDownloadHelper,id,manifest,req.TimeoutSec,guard)
	if err!=nil { s.mu.Unlock(); return Response{Error:err.Error()} }
	count:=0
	for _,other:=range s.handles { if other.privateMode && other.agentBusy { count++ } }
	if count>=maxMachineOperations || !s.activeOperationCapacityLocked() || req.TimeoutSec>s.operationPolicy().MaxExecSeconds {
		resp:=s.denyPolicyLocked(h,"machine_capacity_or_deadline"); s.mu.Unlock(); return resp
	}
	if !s.admitAuditLocked(h,"filesystem_download") { s.mu.Unlock(); return Response{Error:"required admission audit unavailable"} }
	h.agentBusy=true; h.privateMode=true
	l:=transitionLease{s:s,h:h,p:h.pty,name:h.name,deadline:time.Now().Add(time.Duration(req.TimeoutSec)*time.Second)}
	s.mu.Unlock()
	safe:=false
	uncertain:=func(reason string)Response {
		return Response{Error:"RAW_TRANSPORT_UNCERTAIN: "+reason+"; session quarantined; local launcher stop requested if still running; no retry"}
	}
	defer func(){
		if recover()!=nil { safe=false; response=uncertain("internal download protocol failure") }
		s.mu.Lock(); defer s.mu.Unlock()
		h.rawCapture=nil; h.privateFrame=nil; h.agentBusy=false
		if safe && l.checkLocked()==nil && !s.stopping && !childEnded(m) && m.instance==instance && m.generation==generation && m.token==active.Token && managedPromptReady(h.terminalTail,active.prompt) {
			h.privateMode=false
			s.auditLocked(h,"filesystem_download","verified_return")
		} else {
			if safe { response=uncertain("context changed at release") }
			h.agentPoisoned=true; m.uncertainReason="filesystem_download_uncertain"
			s.auditLocked(h,"filesystem_download","uncertain")
			if s.handles[h.name]==h && h.state==StateRunning {
				if e:=s.stopSessionLocked(h,"filesystem_download_uncertain"); e!=nil { s.auditLocked(h,"filesystem_download","local_stop_metadata_failed") }
			}
		}
		s.refreshManagedLocked(h,time.Now())
	}()
	if l.waitPrompt(active.prompt)!=nil { return uncertain("initial prompt unavailable") }
	s.mu.Lock()
	ready:=l.checkLocked()==nil && !s.stopping && !childEnded(m) && expiredContext(m,time.Now(),false)=="" && m.token==active.Token
	if ready { touchContexts(m,time.Now()) }
	s.mu.Unlock()
	if !ready { return uncertain("context changed before dispatch") }
	verify:=func()bool {
		rid,e:=newFrameID(); if e!=nil { return false }
		out,e:=s.privateRound(l,rid,ContextProbe,guard,active.prompt,4096)
		if e!=nil || out.GuardRejected || out.ExitCode!=0 || out.OutputTruncated || strings.TrimSpace(out.Output)!=active.Token { return false }
		s.mu.Lock(); defer s.mu.Unlock()
		ok:=l.checkLocked()==nil && !s.stopping && !childEnded(m) && m.instance==instance && m.generation==generation && m.token==active.Token
		if ok { touchContexts(m,time.Now()) }
		return ok
	}
	// Reject a missing Python dependency without abandoning a healthy
	// terminal. The helper still independently verifies terminal setup.
	rid,e:=newFrameID()
	if e!=nil { return uncertain("capability operation ID unavailable") }
	producer:="if command python3 -I -S -c "+bashQuote("import tty,termios,signal,hashlib,base64,subprocess,json,zlib")+" >/dev/null 2>&1; then builtin printf OK; else builtin printf UNSUPPORTED; fi"
	out,e:=s.privateRound(l,rid,machineCommand(rid,producer),guard,active.prompt,4096)
	if e!=nil { return uncertain("capability probe failed") }
	capability,e:=decodeMachine(rid,out)
	if e!=nil { return uncertain("capability receipt failed") }
	if string(capability.Data)=="UNSUPPORTED" {
		if !verify() { return uncertain("unsupported context not verified") }
		safe=true
		return Response{Error:"UNSUPPORTED: Python 3 download helper unavailable"}
	}
	if string(capability.Data)!="OK" { return uncertain("invalid capability receipt") }
	t,e:=startFilesystemManifest(l,guard,active.prompt,id,wire,manifest,true)
	if e!=nil { return uncertain("download bootstrap not verified: "+e.Error()) }
	hasher:=sha256.New()
	got:=0
	var final FSResult
	var known error
	for _,part:=range parts {
		raw,e:=t.step('R',nil)
		if e!=nil { return uncertain("download receipt not verified: "+e.Error()) }
		payload:=[]byte(raw)
		d:=sha256.Sum256(payload)
		result,e:=decodeFS(part,MachineResult{OperationID:id,InstanceID:instance,ContextGeneration:generation,Size:len(payload),SHA256:hex.EncodeToString(d[:]),Data:payload})
		if e!=nil { known=e; break }
		if result.Metadata==nil || result.Metadata.Size!=int64(req.PayloadSize) {
			known=fmt.Errorf("CONFLICT: download size changed"); break
		}
		if part.Operation=="read" {
			if len(result.Data)!=part.Length || len(result.Data)>MaxFSRead { known=fmt.Errorf("CONFLICT: short download chunk"); break }
			chunk:=result
			chunk.Operation="chunk"
			chunk.Entries=nil
			if enc.Encode(Response{Success:true,Data:chunk})!=nil { return uncertain("download chunk was not delivered") }
			var ack Request
			if dec.Decode(&ack)!=nil || ack.Action!="transfer-ack" || ack.Offset!=part.Offset { return uncertain("download chunk was not acknowledged") }
			hasher.Write(result.Data)
			got+=len(result.Data)
		} else { final=result }
	}
	if e=t.close(); e!=nil || !verify() { return uncertain("download close or shell return not verified") }
	safe=true
	if known!=nil { return Response{Error:known.Error()} }
	sum:=hasher.Sum(nil)
	if got!=req.PayloadSize || final.SHA256!=hex.EncodeToString(sum) { return Response{Error:"CONFLICT: remote checksum differs from download"} }
	final.Operation="download"
	final.Data=nil
	final.Offset=0
	final.EOF=true
	return Response{Success:true,Data:final}
}

// Return one bounded local JSON receipt. The remote side streams one
// chunk at a time over a single verified lease. Local publication remains
// the caller's responsibility.
func (c *Client) FilesystemDownload(name string,r FSRequest,size int,timeout int,guard ShellGuard,w io.Writer)(FSResult,error) {
	if r.Backend!=FSBackendArmored || r.Operation!="stat" || r.validate()!=nil || r.ExpectedInstance=="" ||
		!validFSDigest(r.ExpectedVersion) || size<0 || size>MaxFSInlineFile || timeout<1 || timeout>120 || w==nil {
		return FSResult{},fmt.Errorf("INVALID_REQUEST: pinned armored download required")
	}
	conn,dec,enc,err:=c.dial(time.Duration(timeout)*time.Second + ClientDeadline)
	if err!=nil { return FSResult{},err }
	defer conn.Close()
	if enc.Encode(Request{Version:ProtocolVersion,Action:"filesystem-stream-download",Name:name,FS:&r,PayloadSize:size,TimeoutSec:timeout,ExpectHost:guard.Host,ExpectUser:guard.User,ExpectContext:guard.Context})!=nil {
		return FSResult{},fmt.Errorf("download request was not sent")
	}
	hasher:=sha256.New()
	written:=0
	maxChunk:=0
	for {
		var resp Response
		if dec.Decode(&resp)!=nil { return FSResult{},fmt.Errorf("download response unavailable") }
		if !resp.Success { return FSResult{},fmt.Errorf("%s",resp.Error) }
		part,e:=decodeTask[FSResult](&resp,nil)
		if e!=nil { return FSResult{},e }
		if part.Operation=="chunk" {
			if len(part.Data)==0 || len(part.Data)>MaxFSRead || part.Offset!=int64(written) || written+len(part.Data)>size {
				return FSResult{},fmt.Errorf("INTEGRITY: download chunk exceeds one read")
			}
			if _,e=w.Write(part.Data); e!=nil { return FSResult{},e }
			hasher.Write(part.Data)
			if len(part.Data)>maxChunk { maxChunk=len(part.Data) }
			written+=len(part.Data)
			if enc.Encode(Request{Action:"transfer-ack",Offset:part.Offset})!=nil { return FSResult{},fmt.Errorf("download acknowledgement was not sent") }
			continue
		}
		if part.Operation!="download" || part.Backend!=FSBackendArmored || !taskIDPattern.MatchString(part.OperationID) ||
			part.InstanceID!=r.ExpectedInstance || part.ContextGeneration!=r.ExpectedGeneration || !bytes.Equal(part.Path,r.Path) ||
			part.Metadata==nil || part.Metadata.Type!="file" || part.Metadata.Version!=r.ExpectedVersion || part.Metadata.Size!=int64(size) ||
			len(part.Data)!=0 || part.Offset!=0 || !part.EOF || written!=size || part.SHA256!=hex.EncodeToString(hasher.Sum(nil)) {
			return FSResult{},fmt.Errorf("INTEGRITY: invalid download receipt")
		}
		part.MaxChunk=maxChunk
		return part,nil
	}
}
