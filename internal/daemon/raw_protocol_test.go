package daemon

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestRawProtocolBoundaries(t *testing.T) {
	id:=strings.Repeat("a",32)
	data:=rawFixture(MaxRawProbe)
	begin:=[]byte("echoed bootstrap\r\n\x1e"+id+":B\x1f")
	end:=[]byte("\x1e"+id+":E:0\x1f"+"fixture-prompt:")
	wire:=append([]byte(nil),begin...)
	wire=append(wire,rawPacket(id,'R',0,nil)...)
	wire=append(wire,rawPacket(id,'D',1,data)...)
	wire=append(wire,rawPacket(id,'A',2,nil)...)
	wire=append(wire,end...)
	for _,step:=range []int{1,17,76,77,78,4096,len(wire)} {
		c:=newRawProbeCapture(id,len(data))
		var tail []byte
		for off:=0;off<len(wire);{
			n:=min(off+step,len(wire))
			tail=append(tail,c.feed(wire[off:n])...)
			off=n
		}
		if c.err!=nil || c.count!=3 || !bytes.Equal(c.echo,data) || !c.finish.done || c.finish.exitCode!=0 || c.finish.result().Output!="" || !bytes.Equal(tail,end) {
			t.Fatalf("split %d: unexpected binary capture state: %v",step,c.err)
		}
	}
}

func TestRawProtocolRejectsInvalidPackets(t *testing.T) {
	id:=strings.Repeat("b",32)
	begin:=[]byte("\x1e"+id+":B\x1f")
	for _,kind:=range []string{"nonce","type","sequence","length","hash","payload"} {
		t.Run(kind,func(t *testing.T){
			c:=newRawProbeCapture(id,256)
			c.feed(begin)
			c.feed(rawPacket(id,'R',0,nil))
			data:=rawFixture(256)
			if kind=="payload" { data[7]^=1 }
			packet:=rawPacket(id,'D',1,data)
			switch kind {
			case "nonce": packet[4]^=1
			case "type": packet[36]='A'
			case "sequence": binary.BigEndian.PutUint32(packet[37:41],5)
			case "length": binary.BigEndian.PutUint32(packet[41:45],MaxRawProbe+1)
			case "hash": packet[45]^=1
			}
			if tail:=c.feed(packet); c.err==nil || len(tail)!=0 || c.count!=1 { t.Fatal("malformed packet accepted") }
			if tail:=c.feed(rawPacket(id,'D',1,rawFixture(256))); len(tail)!=0 || c.count!=1 { t.Fatal("resynchronized after corruption") }
		})
	}
	c:=newRawProbeCapture(id,256)
	c.feed(begin)
	c.feed(rawPacket(id,'R',0,nil))
	p:=rawPacket(id,'D',1,rawFixture(256))
	c.feed(p[:len(p)-1])
	if c.err!=nil || c.count!=1 || c.echo!=nil { t.Fatal("accepted incomplete payload") }
	c.feed(p[len(p)-1:])
	if c.err!=nil || c.count!=2 { t.Fatal("failed split payload") }
	c=newRawProbeCapture(id,0)
	c.feed(bytes.Repeat([]byte{'x'},8193))
	if c.err==nil { t.Fatal("unbounded preamble") }
}

func TestRawProbeBootstrapFrame(t *testing.T) {
	id:=strings.Repeat("c",32)
	guard:=ShellGuard{Context:"cp-craftytools-dev.core.craftypenguins.ca|cp-chris|5015|12345678|12345678-1234-1234-1234-123456789012|pid:[4026531836]|mnt:[4026531832]"}
	wire:=guardedShellFrame(id,rawHelperCommand(id,MaxRawProbe,30),guard)
	t.Logf("raw helper bootstrap frame: %d bytes",len(wire))
	if len(wire)>3500 || strings.Count(wire,"\n")!=1 { t.Fatal("bootstrap exceeds physical terminal limit") }
}

func TestManagedRawProbe(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	name:="raw-probe"
	st:=createManaged(t,c,name,host,user,"")
	if _,err:=c.RawProbe(name,0,5,ShellGuard{},"",0); err==nil { t.Fatal("unbound raw probe accepted") }
	waitManagedPrompt(t,c,name,st)
	st,err:=c.BindContext(name,5)
	if err!=nil { t.Fatal(err) }
	guard:=ShellGuard{Context:st.Token}
	if _,err=c.MachineProbe(name,0,5,guard); err!=nil { t.Fatal(err) }
	before,_,err:=c.Read(name,"all",0,0)
	if err!=nil { t.Fatal(err) }
	for _,size:=range []int{0,256,65536} {
		r,e:=c.RawProbe(name,size,20,guard,st.InstanceID,st.Generation)
		if e!=nil { t.Fatalf("raw size %d: %v",size,e) }
		if !r.TerminalRestored || !bytes.Equal(r.Data,rawFixture(size)) { t.Fatalf("raw size %d invalid receipt",size) }
	}
	if _,err=c.RawProbe(name,1,5,guard,st.InstanceID,st.Generation+1); err==nil || !strings.Contains(err.Error(),"CONTEXT_MISMATCH") { t.Fatalf("stale generation: %v",err) }
	if _,err=c.RawProbe(name,MaxRawProbe+1,5,guard,st.InstanceID,st.Generation); err==nil { t.Fatal("oversize raw probe accepted") }
	after,_,err:=c.Read(name,"all",0,0)
	if err!=nil || before!=after { t.Fatal("raw machine traffic leaked into history") }
	out,err:=c.ShellExec(name,"printf healthy",5)
	if err!=nil || out==nil || out.Output!="healthy" { t.Fatal(fmt.Sprintf("normal shell failed after raw probe: %v",err)) }
}

// Exercise the actual embedded Python source on a disposable local PTY.
// A malformed header and a silent peer must both restore termios before
// helper exit. No network or operator session is involved.
func TestRawHelperRestoresOnFailure(t *testing.T) {
	if runtime.GOOS!="linux" { t.Skip("Linux PTY helper") }
	const driver = `
import os,pty,sys,subprocess,termios,select
for mode in ("malformed","timeout"):
 m,s=pty.openpty()
 old=termios.tcgetattr(s)
 p=subprocess.Popen([sys.executable,"-I","-S","-u","-c",sys.argv[1],"a"*32,"0","2"],stdin=s,stdout=s,stderr=subprocess.DEVNULL)
 try:
  got=b""
  while len(got)<77:
   if not select.select([m],[],[],5)[0]: raise AssertionError("READY timeout")
   got+=os.read(m,77-len(got))
  assert got[:37]==b"SLR1"+b"a"*32+b"R"
  if mode=="malformed": assert os.write(m,b"X"*77)==77
  assert p.wait(timeout=5)!=0
  assert termios.tcgetattr(s)==old
 finally:
  if p.poll() is None:
   p.kill()
   p.wait()
  os.close(m)
  os.close(s)
`
	cmd:=exec.Command("python3","-I","-S","-c",driver,rawProbeHelper)
	if out,err:=cmd.CombinedOutput(); err!=nil { t.Fatalf("helper restoration fixture: %v %s",err,out) }
}

// Keep all 256 values (including Docker's usual Ctrl-P Ctrl-Q).
// Check the actual header and body, not only the synthetic fixture.
func TestRawProbeDockerDetachReservation(t *testing.T) {
	id:=strings.Repeat("a",32)
	for _,size:=range []int{0,256,MaxRawProbe} {
		p,q,err:=rawProbePackets(id,size)
		if err!=nil { t.Fatal(err) }
		if len(p)!=rawHeaderSize+size || len(q)!=rawHeaderSize { t.Fatal("packet size mismatch") }
		if !bytes.Equal(p[rawHeaderSize:],rawFixture(size)) { t.Fatal("fixture changed") }
		if size>=256 && !bytes.Contains(p[rawHeaderSize:],[]byte{0x10,0x11}) { t.Fatal("default Docker escape accidentally removed from fixture") }
		if bytes.Contains(append(append([]byte(nil),p...),q...),[]byte(managedDockerDetachBytes)) { t.Fatal("reserved escape on wire") }
	}
	if len(managedDockerDetachBytes)!=8 || managedDockerDetachKeys!=strings.TrimSuffix(strings.Repeat("ctrl-^,",8),",") { t.Fatal("detach key reservation mismatch") }
}
