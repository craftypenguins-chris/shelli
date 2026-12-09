package daemon

import (
	"bytes"
	"crypto/sha256"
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
