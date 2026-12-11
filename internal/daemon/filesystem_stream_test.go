package daemon

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func TestFilesystemStreamBootstrap(t *testing.T) {
	id:=strings.Repeat("a",32)
	guard:=ShellGuard{Context:"cp-craftytools-dev.core.craftypenguins.ca|cp-chris|5015|12345678|12345678-1234-1234-1234-123456789012|pid:[4026531836]|mnt:[4026531832]"}
	worker:=streamFailureGate(machineHelperCommand(filesystemStreamHelper,id,16384,30,strings.Repeat("f",64)),id)
	wire:=guardedShellFrame(id,worker,guard)
	t.Logf("armored filesystem bootstrap frame: %d bytes",len(wire))
	if len(wire)>3500 || strings.Count(wire,"\n")!=1 { t.Fatal("filesystem bootstrap exceeds physical frame limit") }
}

func TestFilesystemStreamPacket(t *testing.T) {
	id:=strings.Repeat("a",32)
	data:=rawFixture(MaxMachinePayload)
	d:=sha256.Sum256(data)
	for _,step:=range []int{1,113,4096,100000} {
		c:=newFilesystemStreamCapture(id)
		c.feed([]byte("\x1e"+id+":B\x1f"))
		c.feed(streamPacket(id,'R',0,nil))
		p:=streamPacket(id,'F',1,data)
		for off:=0;off<len(p); {
			j:=min(off+step,len(p))
			if tail:=c.feed(p[off:j]); len(tail)!=0 { t.Fatal("filesystem payload leaked to shell parser") }
			off=j
		}
		if c.err!=nil || c.count!=2 || !bytes.Equal(c.echo,data) { t.Fatalf("response split %d: %v",step,c.err) }
		end:=[]byte("\x1e"+id+":E:0\x1f")
		tail:=c.feed(append(streamPacket(id,'A',2,d[:]),end...))
		if c.err!=nil || c.count!=3 || !c.finish.done || !bytes.Equal(tail,end) || c.finish.exitCode!=0 { t.Fatalf("close receipt: %v",c.err) }
	}
}

func TestFilesystemStreamRejectsCorruption(t *testing.T) {
	id:=strings.Repeat("b",32)
	for _,kind:=range []string{"nonce","sequence","length","oversize","digest","encoding","trailing","close"} {
		t.Run(kind,func(t *testing.T){
			c:=newFilesystemStreamCapture(id)
			c.feed([]byte("\x1e"+id+":B\x1f"))
			c.feed(streamPacket(id,'R',0,nil))
			data:=[]byte("OK\x00fixture\x00")
			p:=streamPacket(id,'F',1,data)
			switch kind {
			case "nonce": p[4]^=1
			case "sequence": p[44]='2'
			case "length": p[45]='g'
			case "oversize": copy(p[45:53],fmt.Sprintf("%08x",MaxMachinePayload+1))
			case "digest": p[53]^=1
			case "encoding": p[117]='='
			case "trailing": p=append(p,'x')
			}
			c.feed(p)
			if kind=="close" {
				d:=sha256.Sum256(data)
				d[0]^=1
				c.feed(streamPacket(id,'A',2,d[:]))
			}
			if c.err==nil { t.Fatal("corrupt packet accepted") }
		})
	}
}
