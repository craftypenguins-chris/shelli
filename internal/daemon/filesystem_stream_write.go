package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

const maxFilesystemProducer = 16384

// Only internal, daemon-generated producers reach this function. The
// bootstrap pins the complete source independently of the packet digest.
func filesystemArmoredWire(id,producer string,timeout int,guard ShellGuard)(string,error) {
	if len(producer)==0 || len(producer)>maxFilesystemProducer { return "",fmt.Errorf("filesystem producer exceeds armored request limit") }
	d:=sha256.Sum256([]byte(producer))
	worker:=streamFailureGate(machineHelperCommand(filesystemStreamHelper,id,len(producer),timeout,hex.EncodeToString(d[:])),id)
	wire:=guardedShellFrame(id,worker,guard)
	if len(wire)>3500 { return "",fmt.Errorf("armored filesystem bootstrap exceeds safe PTY line length") }
	return wire,nil
}

// One armored round within the already-reserved write transaction lease.
// The helper is readied before dispatching a mutation; its source is
// pinned in the bootstrap. A grant is checked under Server.mu on EVERY
// partial request write, including its final byte. A partially dispatched
// request is never replayed. Closing/verifying and pinned-stage cleanup
// do not require a grant, but still require a healthy unexpired context.
func (s *Server) filesystemArmoredWriteRound(l transitionLease,guard ShellGuard,prompt,producer string,mutation bool,timeout int)(string,error) {
	h:=l.h
	id,err:=newFrameID()
	if err!=nil { return "",err }
	wire,err:=filesystemArmoredWire(id,producer,timeout,guard)
	if err!=nil { return "",err }
	checkLocked:=func()error {
		if e:=l.checkLocked(); e!=nil { return e }
		m:=h.managed
		if s.stopping || m==nil || childEnded(m) || !h.agentBusy || !h.privateMode || !s.filesystemWriter || h.agentPoisoned || m.token!=guard.Context || expiredContext(m,time.Now(),true)!="" {
			return fmt.Errorf("armored write context lost")
		}
		return nil
	}
	settings:=func()([]byte,error){
		rid,e:=newFrameID(); if e!=nil { return nil,e }
		out,e:=s.privateRound(l,rid,machineCommand(rid,"command stty -g"),guard,prompt,4096)
		if e!=nil { return nil,e }
		v,e:=decodeMachine(rid,out)
		if e!=nil || len(v.Data)==0 || len(v.Data)>1024 { return nil,fmt.Errorf("terminal settings not verified") }
		return v.Data,nil
	}
	before,err:=settings()
	if err!=nil { return "",err }
	cap:=newFilesystemStreamCapture(id)
	s.mu.Lock()
	if err=checkLocked(); err!=nil { s.mu.Unlock(); return "",err }
	if !managedPromptReady(h.terminalTail,prompt) { s.mu.Unlock(); return "",fmt.Errorf("armored write prompt unavailable") }
	h.rawCapture=cap
	h.privateFrame=cap.finish
	h.terminalTail=""
	s.mu.Unlock()
	// Bootstrap itself has no write side effects. Authorization is checked
	// again when the pinned producer packet is actually dispatched.
	if err=s.writePrivateLine(l,cap.finish,wire); err!=nil { return "",err }
	wait:=func(n int,finish bool)error {
		for {
			s.mu.Lock()
			e:=checkLocked()
			if e==nil { e=cap.err }
			if e==nil && cap.count>n { e=fmt.Errorf("unexpected armored response") }
			ok:=cap.count==n && (!finish || (cap.finish.done && managedPromptReady(h.terminalTail,prompt)))
			s.mu.Unlock()
			if e!=nil { return e }
			if ok { return nil }
			time.Sleep(10*time.Millisecond)
		}
	}
	send:=func(packet []byte,phase int,grant bool)error {
		return sendPrivateLine(packet,func(b []byte)(int,error){
			s.mu.Lock(); defer s.mu.Unlock()
			if e:=checkLocked(); e!=nil { return 0,e }
			if h.rawCapture!=cap || cap.err!=nil || cap.count!=phase { return 0,fmt.Errorf("armored write dispatch context lost") }
			if grant && (!s.operationPolicy().AllowFilesystemWrites || !filesystemGrantActive(h,time.Now())) {
				return 0,fmt.Errorf("filesystem write authorization lost during dispatch")
			}
			return writePrivateChunk(l.p.File(),b)
		})
	}
	if err=wait(1,false); err!=nil { return "",err }
	if err=send(streamPacket(id,'P',1,[]byte(producer)),1,mutation); err!=nil { return "",err }
	if err=wait(2,false); err!=nil { return "",err }
	s.mu.Lock()
	result:=append([]byte(nil),cap.echo...)
	s.mu.Unlock()
	d:=sha256.Sum256(result)
	if err=send(streamPacket(id,'Q',2,d[:]),2,false); err!=nil { return "",err }
	if err=wait(3,true); err!=nil { return "",err }
	s.mu.Lock()
	out:=cap.finish.result()
	h.rawCapture=nil
	h.privateFrame=nil
	s.mu.Unlock()
	if !out.Completed || out.GuardRejected || out.ExitCode!=0 || out.OutputTruncated || out.Output!="" { return "",fmt.Errorf("armored write helper return not verified") }
	after,err:=settings()
	if err!=nil || !bytes.Equal(before,after) { return "",fmt.Errorf("terminal restoration not verified") }
	return string(result),nil
}
