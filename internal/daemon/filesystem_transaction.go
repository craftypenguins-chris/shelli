package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"strconv"
	"time"
)

const maxFilesystemManifest=32768

// Only fixed daemon-generated argv, including the exact path and bytes
// authorized by the request. Parent and stage identities are filled by
// the worker from its own stage receipt, never from later client input.
func filesystemWriteManifest(r FSWriteRequest,id,prefix,mode,digest string)([]byte,error) {
	plan:=map[string][]string{
		"S":fsWriteArgv(fsWriteStage,fsWriteArgs(r,id,"-","-",mode)...),
		"W":fsWriteArgv(fsWriteAppendSource(true),fsWriteArgs(r,id,"-","-","","0")...),
		"C":fsWriteArgv(fsWriteArmoredCommitSource(r.Create),fsWriteArgs(r,id,"-","-",digest,strconv.Itoa(len(r.Data)),mode,prefix,r.ExpectedVersion,r.ExpectedSHA256)...),
		"D":fsWriteArgv(fsWriteCleanup,fsWriteArgs(r,id,"-","-")...),
	}
	size:=len(r.Data)
	hashes:=[]string{}
	if len(r.Data)>0 || r.ContentSHA256=="" {
		for off:=0;off<size;off+=fsArmoredWriteChunk {
			end:=min(off+fsArmoredWriteChunk,size)
			hashes=append(hashes,fsWriteHash(r.Data[off:end]))
		}
	} else {
		size=r.Size
		if r.ChunkSHA256!=nil { hashes=r.ChunkSHA256 }
	}
	plan["H"]=hashes
	plan["C"]=fsWriteArgv(fsWriteArmoredCommitSource(r.Create),fsWriteArgs(r,id,"-","-",digest,strconv.Itoa(size),mode,prefix,r.ExpectedVersion,r.ExpectedSHA256)...)
	raw,err:=json.Marshal(plan)
	if err!=nil || len(raw)>maxFilesystemManifest { return nil,fmt.Errorf("invalid filesystem transaction manifest size") }
	return raw,nil
}

func filesystemTransactionWire(id string,manifest []byte,timeout int,guard ShellGuard)(string,error) {
	return filesystemManifestWire(filesystemTransactionHelper,id,manifest,timeout,guard)
}

func filesystemManifestWire(helper,id string,manifest []byte,timeout int,guard ShellGuard)(string,error) {
	if len(manifest)==0 || len(manifest)>maxFilesystemManifest { return "",fmt.Errorf("invalid filesystem transaction manifest size") }
	d:=sha256.Sum256(manifest)
	worker:=streamFailureGate(machineHelperCommand(helper,id,len(manifest),timeout,hex.EncodeToString(d[:])),id)
	wire:=guardedShellFrame(id,worker,guard)
	if len(wire)>3500 { return "",fmt.Errorf("filesystem transaction bootstrap exceeds safe PTY line length (%d/3500)",len(wire)) }
	return wire,nil
}

func newFilesystemTransactionCapture(id string,manifest []byte)*rawProbeCapture {
	r:=newRawProbeCapture(id,0)
	r.stream=true
	r.transaction=true
	d:=sha256.Sum256(manifest)
	r.expected=[]streamExpected{
		{'R',0,nil,streamPacket(id,'R',0,nil)},
		{'H',1,d[:],streamPacket(id,'H',1,d[:])},
		{'X',2,nil,nil},
	}
	return r
}

// The idle sentinel prevents late or unsolicited bytes from falling
// through into the ordinary shell parser. Only an explicit close removes it.
func (r *rawProbeCapture) armTransactionResponse(kind byte,seq int,data []byte)error {
	if !r.transaction || r.err!=nil || r.count!=seq || seq<2 || seq>MaxFSArmoredWriteBytes/fsArmoredWriteChunk+5 || r.count!=len(r.expected)-1 ||
		r.expected[seq].kind!='X' || len(r.pending)!=0 || r.matched!=0 || r.finish.done {
		return fmt.Errorf("invalid filesystem transaction boundary")
	}
	if kind!='F' && kind!='A' { return fmt.Errorf("invalid transaction response kind") }
	e:=streamExpected{kind,seq,data,nil}
	if kind=='A' { e.wire=streamPacket(r.id,kind,seq,data) }
	r.echo=nil
	r.expected[seq]=e
	if kind=='F' { r.expected=append(r.expected,streamExpected{'X',seq+1,nil,nil}) }
	return nil
}

type filesystemTransaction struct {
	download bool
	l transitionLease
	guard ShellGuard
	prompt string
	id string
	cap *rawProbeCapture
	before []byte
	digest hash.Hash
	seq int
}

func (t *filesystemTransaction) checkLocked()error {
	l,h:=t.l,t.l.h
	s:=l.s
	if e:=l.checkLocked(); e!=nil { return e }
	m:=h.managed
	if s.stopping || m==nil || childEnded(m) || !h.agentBusy || !h.privateMode || (!t.download && !s.filesystemWriter) || h.agentPoisoned || m.token!=t.guard.Context || expiredContext(m,time.Now(),true)!="" {
		return fmt.Errorf("filesystem transaction context lost")
	}
	return nil
}

func (t *filesystemTransaction) settings()([]byte,error) {
	rid,e:=newFrameID(); if e!=nil { return nil,e }
	out,e:=t.l.s.privateRound(t.l,rid,machineCommand(rid,"command stty -g"),t.guard,t.prompt,4096)
	if e!=nil { return nil,e }
	v,e:=decodeMachine(rid,out)
	if e!=nil || len(v.Data)==0 || len(v.Data)>1024 { return nil,fmt.Errorf("terminal settings not verified") }
	return v.Data,nil
}

func (t *filesystemTransaction) wait(n int,finish bool)error {
	s,h:=t.l.s,t.l.h
	for {
		s.mu.Lock()
		e:=t.checkLocked()
		if e==nil { e=t.cap.err }
		if e==nil && t.cap.count>n { e=fmt.Errorf("unexpected transaction response") }
		ok:=t.cap.count==n && (!finish || (t.cap.finish.done && managedPromptReady(h.terminalTail,t.prompt)))
		s.mu.Unlock()
		if e!=nil { return e }
		if ok { return nil }
		time.Sleep(10*time.Millisecond)
	}
}

func (t *filesystemTransaction) send(packet []byte,phase int,grant bool)error {
	s,h:=t.l.s,t.l.h
	return sendPrivateLine(packet,func(b []byte)(int,error){
		s.mu.Lock(); defer s.mu.Unlock()
		if e:=t.checkLocked(); e!=nil { return 0,e }
		if h.rawCapture!=t.cap || t.cap.err!=nil || t.cap.count!=phase { return 0,fmt.Errorf("transaction dispatch context lost") }
		if grant && (!s.operationPolicy().AllowFilesystemWrites || !filesystemGrantActive(h,time.Now())) { return 0,fmt.Errorf("filesystem write authorization lost during dispatch") }
		return writePrivateChunk(t.l.p.File(),b)
	})
}

func startFilesystemTransaction(l transitionLease,guard ShellGuard,prompt,id,wire string,manifest []byte)(*filesystemTransaction,error) {
	return startFilesystemManifest(l,guard,prompt,id,wire,manifest,false)
}

func startFilesystemManifest(l transitionLease,guard ShellGuard,prompt,id,wire string,manifest []byte,download bool)(*filesystemTransaction,error) {
	s,h:=l.s,l.h
	t:=&filesystemTransaction{download:download,l:l,guard:guard,prompt:prompt,id:id,cap:newFilesystemTransactionCapture(id,manifest),digest:sha256.New(),seq:2}
	t.cap.download=download
	t.digest.Write(manifest)
	var err error
	t.before,err=t.settings()
	if err!=nil { return nil,err }
	s.mu.Lock()
	if err=t.checkLocked(); err!=nil { s.mu.Unlock(); return nil,err }
	if !managedPromptReady(h.terminalTail,prompt) { s.mu.Unlock(); return nil,fmt.Errorf("filesystem transaction prompt unavailable") }
	h.rawCapture=t.cap
	h.privateFrame=t.cap.finish
	h.terminalTail=""
	s.mu.Unlock()
	if err=s.writePrivateLine(l,t.cap.finish,wire); err!=nil { return nil,err }
	if err=t.wait(1,false); err!=nil { return nil,err }
	// The manifest is inert until a separate one-byte trigger is received.
	if err=t.send(streamPacket(id,'P',1,manifest),1,false); err!=nil { return nil,err }
	if err=t.wait(2,false); err!=nil { return nil,err }
	return t,nil
}

func (t *filesystemTransaction) step(op byte,chunk []byte)(string,error) {
	s,h:=t.l.s,t.l.h
	if (t.download && op!='R') || (!t.download && op!='S' && op!='W' && op!='C' && op!='D') { return "",fmt.Errorf("invalid filesystem transaction operation") }
	if (op=='W' && (len(chunk)==0 || len(chunk)>fsArmoredWriteChunk)) || (op!='W' && len(chunk)!=0) { return "",fmt.Errorf("invalid transaction chunk") }
	mutation:=!t.download && op!='D'
	s.mu.Lock()
	if err:=t.checkLocked(); err!=nil { s.mu.Unlock(); return "",err }
	if mutation && (!s.operationPolicy().AllowFilesystemWrites || !filesystemGrantActive(h,time.Now())) { s.mu.Unlock(); return "",errArmoredWriteNotAdmitted }
	if err:=t.cap.armTransactionResponse('F',t.seq,nil); err!=nil { s.mu.Unlock(); return "",err }
	s.mu.Unlock()
	if err:=t.send(streamPacket(t.id,'P',t.seq,append([]byte{op},chunk...)),t.seq,mutation); err!=nil { return "",err }
	if err:=t.wait(t.seq+1,false); err!=nil { return "",err }
	s.mu.Lock()
	result:=append([]byte(nil),t.cap.echo...)
	s.mu.Unlock()
	d:=sha256.Sum256(result)
	t.digest.Write(d[:])
	t.seq++
	return string(result),nil
}

func (t *filesystemTransaction) close()error {
	s,h:=t.l.s,t.l.h
	d:=t.digest.Sum(nil)
	s.mu.Lock()
	if err:=t.checkLocked(); err!=nil { s.mu.Unlock(); return err }
	if err:=t.cap.armTransactionResponse('A',t.seq,d); err!=nil { s.mu.Unlock(); return err }
	s.mu.Unlock()
	if err:=t.send(streamPacket(t.id,'Q',t.seq,d),t.seq,false); err!=nil { return err }
	if err:=t.wait(t.seq+1,true); err!=nil { return err }
	s.mu.Lock()
	out:=t.cap.finish.result()
	h.rawCapture=nil
	h.privateFrame=nil
	s.mu.Unlock()
	if !out.Completed || out.GuardRejected || out.ExitCode!=0 || out.OutputTruncated || out.Output!="" { return fmt.Errorf("transaction helper return not verified") }
	after,err:=t.settings()
	if err!=nil || !bytes.Equal(t.before,after) { return fmt.Errorf("transaction terminal restoration not verified") }
	return nil
}
