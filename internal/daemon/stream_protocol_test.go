package daemon

import (
	"bytes"
	"crypto/sha256"
	"os"
	"os/exec"
	"path/filepath"
	"time"
	"runtime"
	"strings"
	"testing"
)

func TestStreamProtocol(t *testing.T) {
	id:=strings.Repeat("d",32)
	for _,n:=range []int{0,1,2,3,65535,65536,65537,MaxStreamProbe} {
		data:=make([]byte,n)
		for i:=range data { data[i]=byte(i) }
		// Include the formerly reserved Docker escape as actual content.
		copy(data,[]byte(managedDockerDetachBytes))
		r:=newStreamCapture(id,data)
		wire:=[]byte("\x1e"+id+":B\x1f")
		for _,e:=range r.expected {
			p:=e.wire
			if len(p)!=streamHeaderSize+(len(e.data)*4+2)/3 { t.Fatal("packet length") }
			for _,c:=range p {
				if !(c>='a' && c<='z'||c>='A' && c<='Z'||c>='0' && c<='9'||c=='-'||c=='_') { t.Fatalf("non-armored byte %x",c) }
			}
			wire=append(wire,p...)
		}
		end:=[]byte("\x1e"+id+":E:0\x1f"+"prompt:")
		wire=append(wire,end...)
		for _,step:=range []int{1,113,4096,len(wire)} {
			c:=newStreamCapture(id,data)
			var tail []byte
			for off:=0;off<len(wire);{
				j:=min(off+step,len(wire))
				tail=append(tail,c.feed(wire[off:j])...)
				off=j
			}
			if c.err!=nil || c.count!=c.finalCount() || !bytes.Equal(c.echo,data) || !c.finish.done || c.finish.exitCode!=0 || c.finish.result().Output!="" || !bytes.Equal(tail,end) { t.Fatalf("n=%d step=%d: %v",n,step,c.err) }
		}
	}
}

func TestStreamProtocolRejectsCorruption(t *testing.T) {
	id:=strings.Repeat("e",32)
	data:=[]byte("fixture\x00\xff")
	for _,at:=range []int{0,4,36,37,45,53,117} {
		c:=newStreamCapture(id,data)
		c.feed([]byte("\x1e"+id+":B\x1f"))
		c.feed(streamPacket(id,'R',0,nil))
		p:=streamPacket(id,'D',1,data)
		p[at]^=1
		c.feed(p)
		if c.err==nil || c.count!=1 || len(c.echo)!=0 { t.Fatalf("accepted corruption at %d",at) }
		c.feed(streamPacket(id,'D',1,data))
		if c.count!=1 { t.Fatal("resynced after corruption") }
	}
	c:=newStreamCapture(id,data)
	c.feed([]byte("\x1e"+id+":B\x1f"))
	c.feed(streamPacket(id,'R',0,nil))
	c.feed(streamPacket(id,'D',1,data))
	d:=sha256.Sum256(data)
	d[0]^=1
	c.feed(streamPacket(id,'A',2,d[:]))
	if c.err==nil || c.count!=2 { t.Fatal("bad aggregate digest accepted") }
}

func TestStreamProbeBootstrapFrame(t *testing.T) {
	id:=strings.Repeat("a",32)
	guard:=ShellGuard{Context:"cp-craftytools-dev.core.craftypenguins.ca|cp-chris|5015|12345678|12345678-1234-1234-1234-123456789012|pid:[4026531836]|mnt:[4026531832]"}
	wire:=guardedShellFrame(id,streamFailureGate(machineHelperCommand(streamProbeHelper,id,MaxStreamProbe,30,streamEchoMode),id),guard)
	t.Logf("armored helper bootstrap frame: %d bytes",len(wire))
	if len(wire)>3500 || strings.Count(wire,"\n")!=1 { t.Fatal("bootstrap exceeds physical line limit") }
}

func TestManagedStreamProbe(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	name:="stream-probe"
	st:=createManaged(t,c,name,host,user,"")
	if _,err:=c.StreamProbe(name,nil,5,ShellGuard{},"",0); err==nil { t.Fatal("unbound stream accepted") }
	waitManagedPrompt(t,c,name,st)
	st,err:=c.BindContext(name,5)
	if err!=nil { t.Fatal(err) }
	guard:=ShellGuard{Context:st.Token}
	if _,err=c.MachineProbe(name,0,5,guard); err!=nil { t.Fatal(err) }
	before,_,err:=c.Read(name,"all",0,0)
	if err!=nil { t.Fatal(err) }
	for _,n:=range []int{0,65537,MaxStreamProbe} {
		data:=make([]byte,n)
		for i:=range data { data[i]=byte(i) }
		copy(data,[]byte(managedDockerDetachBytes+"\r\n$(printf not-executed)\x00\xff"))
		r,e:=c.StreamProbe(name,data,20,guard,st.InstanceID,st.Generation)
		if e!=nil || !r.TerminalRestored || !bytes.Equal(r.Data,data) { t.Fatalf("stream %d: %v",n,e) }
	}
	if _,err=c.StreamProbe(name,nil,5,guard,st.InstanceID,st.Generation+1); err==nil { t.Fatal("stale stream pin accepted") }
	if _,err=c.StreamProbe(name,make([]byte,MaxStreamProbe+1),5,guard,st.InstanceID,st.Generation); err==nil { t.Fatal("oversized stream accepted") }
	after,_,err:=c.Read(name,"all",0,0)
	if err!=nil || before!=after { t.Fatal("stream traffic leaked to history") }
	out,err:=c.ShellExec(name,"printf healthy",5)
	if err!=nil || out.Output!="healthy" { t.Fatalf("shell failed after stream: %v",err) }
}


func TestStreamPlanBoundaries(t *testing.T) {
	data:=make([]byte,streamChunk+1)
	for i:=range data { data[i]=byte(i) }
	for _,p:=range []streamPlan{{streamEchoMode,-1},{streamHashMode,-1},{streamEchoMode,0},{streamHashMode,1},{streamHashMode,2}} {
		if err:=p.validate(len(data)); err!=nil { t.Fatal(err) }
		r:=newPlannedStreamCapture(strings.Repeat("a",32),data,p)
		r.feed([]byte("\x1e"+r.id+":B\x1f"))
		for _,e:=range r.expected { r.feed(e.wire) }
		want:=p.accepted(data)
		if p.mode==streamHashMode { want=nil }
		if r.err!=nil || r.count!=r.finalCount() || !bytes.Equal(r.echo,want) { t.Fatalf("plan %+v: %v",p,r.err) }
	}
	for _,p:=range []streamPlan{{"exec",-1},{streamEchoMode,-2},{streamHashMode,3}} {
		if p.validate(len(data))==nil { t.Fatalf("invalid plan accepted: %+v",p) }
	}
}

func TestManagedStreamOptions(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	name:="stream-options"
	st:=createManaged(t,c,name,host,user,"")
	waitManagedPrompt(t,c,name,st)
	st,err:=c.BindContext(name,5)
	if err!=nil { t.Fatal(err) }
	guard:=ShellGuard{Context:st.Token}
	if _,err=c.MachineProbe(name,0,5,guard); err!=nil { t.Fatal(err) }
	before,_,err:=c.Read(name,"all",0,0)
	if err!=nil { t.Fatal(err) }
	data:=make([]byte,streamChunk+17)
	for i:=range data { data[i]=byte(i) }
	r,err:=c.StreamProbeWithOptions(name,data,20,guard,st.InstanceID,st.Generation,streamHashMode,nil)
	if err!=nil || r.Cancelled || len(r.Data)!=0 || r.Size!=len(data) { t.Fatalf("hash receipt: %v",err) }
	for _,boundary:=range []int{0,1,2} {
		r,err=c.StreamProbeWithOptions(name,data,20,guard,st.InstanceID,st.Generation,streamHashMode,&boundary)
		if err!=nil || !r.Cancelled || !r.TerminalRestored || r.Size!=min(len(data),boundary*streamChunk) || len(r.Data)!=0 { t.Fatalf("cancel %d: %v",boundary,err) }
	}
	after,_,err:=c.Read(name,"all",0,0)
	if err!=nil || before!=after { t.Fatal("stream options leaked to history") }
	out,err:=c.ShellExec(name,"printf healthy",5)
	if err!=nil || out.Output!="healthy" { t.Fatalf("shell failed after stream options: %v",err) }
}

// A real PTY, a disposable foreground Bash gate and a worker that can be
// killed independently. Even a deliberately submitted harmless sentinel
// command must not be evaluated after worker failure. The fixture kills
// only its own process group on cleanup.
func TestStreamFailureGateWorkerDeath(t *testing.T) {
	if runtime.GOOS!="linux" { t.Skip("Linux PTY fixture") }
	id:=strings.Repeat("c",32)
	worker:="command python3 -I -S -u -c "+bashQuote("import os,time; print('WORKER'+str(os.getpid()),flush=True); time.sleep(60)")+" 2>/dev/null"
	gate:=streamFailureGate(worker,id)
	const driver = `
import os,pty,sys,subprocess,termios,select,signal,time,re
m,s=pty.openpty()
p=subprocess.Popen(["bash","--noprofile","--norc","-c",sys.argv[1]+"; builtin printf RETURNED"],stdin=s,stdout=s,stderr=s,start_new_session=True)
def until(pattern):
 b=b""
 end=time.monotonic()+5
 while time.monotonic()<end:
  if not select.select([m],[],[],0.1)[0]: continue
  b+=os.read(m,8192)
  match=re.search(pattern,b)
  if match: return match
 raise AssertionError("gate fixture marker unavailable")
try:
 pid=int(until(rb"WORKER([0-9]+)\r?\n").group(1))
 os.kill(pid,signal.SIGKILL)
 until(b"SLF2"+b"c"*32)
 os.write(m,b"builtin printf SHOULD_NOT_EXECUTE\n")
 end=time.monotonic()+1.2
 output=b""
 while time.monotonic()<end:
  if select.select([m],[],[],0.1)[0]: output+=os.read(m,8192)
 assert b"SHOULD_NOT_EXECUTE" not in output and b"RETURNED" not in output
 assert p.poll() is None
finally:
 try: os.killpg(p.pid,signal.SIGKILL)
 except ProcessLookupError: pass
 p.wait(timeout=5)
 os.close(m)
 os.close(s)
`
	cmd:=exec.Command("python3","-I","-S","-c",driver,gate)
	if out,err:=cmd.CombinedOutput(); err!=nil { t.Fatalf("failure gate fixture: %v %s",err,out) }
}


func TestStreamLiveCloseBoundary(t *testing.T) {
	id:=strings.Repeat("c",32)
	data:=make([]byte,streamChunk+1)
	c:=newStreamCapture(id,data)
	c.feed([]byte("\x1e"+id+":B\x1f"))
	c.feed(streamPacket(id,'R',0,nil))
	d:=sha256.Sum256(data[:streamChunk])
	p:=streamPacket(id,'D',1,data[:streamChunk])
	c.feed(p[:len(p)-1])
	if c.replaceStreamClose(1,d[:])==nil { t.Fatal("cancel accepted during partial response") }
	c.feed(p[len(p)-1:])
	if err:=c.replaceStreamClose(2,d[:]); err!=nil { t.Fatal(err) }
	c.feed(streamPacket(id,'K',2,d[:]))
	c.feed([]byte("\x1e"+id+":E:0\x1f"))
	if c.err!=nil || !c.finish.done || c.count!=c.finalCount() || len(c.echo)!=streamChunk { t.Fatal("cancelled prefix not verified") }
}

func TestManagedStreamLiveCancel(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	name:="stream-live-cancel"
	st:=createManaged(t,c,name,host,user,"")
	waitManagedPrompt(t,c,name,st)
	st,err:=c.BindContext(name,5)
	if err!=nil { t.Fatal(err) }
	guard:=ShellGuard{Context:st.Token}
	data:=rawFixture(MaxStreamProbe)
	type outcome struct { result RawProbeResult; err error }
	done:=make(chan outcome,1)
	go func(){
		r,e:=c.StreamProbeWithOptions(name,data,20,guard,st.InstanceID,st.Generation,streamHashMode,nil)
		done<-outcome{r,e}
	}()
	var status StreamStatus
	deadline:=time.Now().Add(5*time.Second)
	for time.Now().Before(deadline) {
		status,err=c.StreamStatus(name,"")
		if err==nil && (status.State=="starting" || status.State=="transferring") { break }
		time.Sleep(5*time.Millisecond)
	}
	if err!=nil || status.OperationID=="" { t.Fatalf("active stream not found: %v",err) }
	if _,err=c.CancelStream(name,status.OperationID,st.InstanceID,st.Generation+1); err==nil { t.Fatal("stale cancel accepted") }
	if _,err=c.CancelStream(name,status.OperationID,st.InstanceID,st.Generation); err!=nil { t.Fatalf("live cancellation admission: %v",err) }
	select {
	case o:=<-done:
		if o.err!=nil || !o.result.LiveCancelled || !o.result.Cancelled || !o.result.TerminalRestored || o.result.Size>len(data) { t.Fatalf("live cancellation receipt: %+v %v",o.result.MachineResult,o.err) }
		final,e:=c.StreamStatus(name,status.OperationID)
		if e!=nil || final.State!="cancelled" || !final.CancelRequested || !final.TerminalRestored || final.FinishedAt==nil || final.AcknowledgedBytes!=o.result.Size || final.LauncherStopRequested { t.Fatalf("final status %+v: %v",final,e) }
	case <-time.After(25*time.Second): t.Fatal("stream did not finish")
	}
	if _,err=c.CancelStream(name,status.OperationID,st.InstanceID,st.Generation); err==nil { t.Fatal("finished cancel accepted") }
	if _,err=c.StreamProbe(name,nil,10,guard,st.InstanceID,st.Generation); err!=nil { t.Fatal(err) }
	if _,err=c.StreamStatus(name,status.OperationID); err==nil { t.Fatal("replaced operation still visible") }
	if _,err=c.CancelStream(name,status.OperationID,st.InstanceID,st.Generation); err==nil { t.Fatal("replaced operation cancelled") }
	out,err:=c.ShellExec(name,"printf healthy",5)
	if err!=nil || out.Output!="healthy" { t.Fatalf("shell after live cancel: %v",err) }
}

func TestManagedStreamFailureStopsLauncher(t *testing.T) {
	if runtime.GOOS!="linux" { t.Skip("Linux PTY fixture") }
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	name:="stream-fail-stop"
	st:=createManaged(t,c,name,host,user,"")
	waitManagedPrompt(t,c,name,st)
	st,err:=c.BindContext(name,5)
	if err!=nil { t.Fatal(err) }
	realPython,err:=exec.LookPath("python3")
	if err!=nil { t.Fatal(err) }
	dir:=t.TempDir()
	// Capability checks still run real Python. The disposable foreground
	// worker fails before READY; no production fault injection RPC.
	script:="#!/bin/bash\nfor a in \"$@\"; do [[ $a == -u ]] && exit 7; done\nexec "+bashQuote(realPython)+" \"$@\"\n"
	if err=os.WriteFile(filepath.Join(dir,"python3"),[]byte(script),0700); err!=nil { t.Fatal(err) }
	if _,err=c.ShellExec(name,"export PATH="+bashQuote(dir)+":\"$PATH\"",5); err!=nil { t.Fatal(err) }
	guard:=ShellGuard{Context:st.Token}
	if _,err=c.StreamProbe(name,[]byte("fixture"),10,guard,st.InstanceID,st.Generation); err==nil || !strings.Contains(err.Error(),"RAW_TRANSPORT_UNCERTAIN") { t.Fatalf("worker failure: %v",err) }
	status,err:=c.StreamStatus(name,"")
	if err!=nil || status.State!="uncertain" || !status.LauncherStopRequested || status.TerminalRestored || status.FinishedAt==nil { t.Fatalf("failure status %+v: %v",status,err) }
	m,err:=c.ManagedContext(name)
	if err!=nil || m.State!="stopped" { t.Fatalf("local launcher not stopped: %+v %v",m,err) }
	if _,err=c.StreamProbe(name,nil,5,guard,st.InstanceID,st.Generation); err==nil { t.Fatal("stopped session reused") }
}
