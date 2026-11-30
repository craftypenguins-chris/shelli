package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"
)

func machineTestWire(id string,data []byte) string {
	digest:=sha256.Sum256(data)
	return fmt.Sprintf("\x1e%s:P:%d:%x\x1f%s\x1e%s:Q\x1f",id,len(data),digest,base64.StdEncoding.EncodeToString(data),id)
}

func TestMachinePayloadEverySplit(t *testing.T) {
	id:="0123456789abcdef0123456789abcdef"
	data:=make([]byte,256)
	for i:=range data { data[i]=byte(i) }
	payload:=machineTestWire(id,data)
	wire:="echoed command\r\n\x1e"+id+":B\x1f"+payload+"\x1e"+id+":E:0\x1fignored prompt"
	for i:=0;i<=len(wire);i++ {
		f:=newFrameCapture(id,maxMachineFrame)
		f.feed([]byte(wire[:i]))
		f.feed([]byte(wire[i:]))
		got,err:=decodeMachine(id,f.result())
		if err!=nil || !bytes.Equal(got.Data,data) { t.Fatalf("split %d failed: %v",i,err) }
	}
	f:=newFrameCapture(id,maxMachineFrame)
	for _,b:=range []byte(wire) { f.feed([]byte{b}) }
	if got,err:=decodeMachine(id,f.result()); err!=nil || !bytes.Equal(got.Data,data) { t.Fatalf("single byte splits: %v",err) }
}

func TestMachinePayloadRejectsCorruption(t *testing.T) {
	id:="abc"
	valid:=machineTestWire(id,[]byte("x"))
	for name,output:=range map[string]string{
		"truncated":valid[:len(valid)-1],
		"extra":"unexpected"+valid,
		"trailing":valid+"extra",
		"wrong nonce":strings.ReplaceAll(valid,id,"wrong"),
		"wrong length":strings.Replace(valid,":P:1:",":P:2:",1),
		"noncanonical length":strings.Replace(valid,":P:1:",":P:01:",1),
		"oversize":strings.Replace(valid,":P:1:",":P:65537:",1),
		"wrong hash":strings.Replace(valid,fmt.Sprintf("%x",sha256.Sum256([]byte("x"))),strings.Repeat("0",64),1),
		"bad encoding":strings.Replace(valid,"eA==","eB==",1),
		"bad bytes":strings.Replace(valid,"eA==","!!!!",1),
		"newline":strings.Replace(valid,"eA==","eA==\r\n",1),
		"duplicate":valid+valid,
	} {
		t.Run(name,func(t *testing.T){
			if _,err:=decodeMachine(id,ShellResult{Completed:true,Output:output}); err==nil { t.Fatal("invalid payload accepted") }
		})
	}
	for _,r:=range []ShellResult{
		{Output:valid},
		{Completed:true,Output:valid,ExitCode:1},
		{Completed:true,Output:valid,GuardRejected:true},
		{Completed:true,Output:valid,OutputTruncated:true},
	} {
		if _,err:=decodeMachine(id,r); err==nil { t.Fatal("invalid completion accepted") }
	}
	for _,size:=range []int{0,MaxMachinePayload} {
		data:=make([]byte,size)
		got,err:=decodeMachine(id,ShellResult{Completed:true,Output:machineTestWire(id,data)})
		if err!=nil || !bytes.Equal(data,got.Data) { t.Fatalf("boundary %d: %v",size,err) }
	}
}

func TestManagedMachineProbe(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	name:="machine-test"
	st:=createManaged(t,c,name,host,user,"")
	if _,err:=c.MachineProbe(name,10,5,ShellGuard{}); err==nil { t.Fatal("unbound probe accepted") }
	waitManagedPrompt(t,c,name,st)
	initial,err:=c.BindContext(name,5)
	if err!=nil { t.Fatal(err) }
	for _,size:=range []int{0,1,30,256,MaxMachinePayload} {
		before,_,err:=c.Read(name,"all",0,0)
		if err!=nil { t.Fatal(err) }
		r,err:=c.MachineProbe(name,size,10,ShellGuard{Context:initial.Token})
		if err!=nil || r.Size!=size || r.InstanceID!=initial.InstanceID || r.ContextGeneration!=initial.Generation { t.Fatalf("probe size %d: %v",size,err) }
		want:=make([]byte,size)
		copy(want,machineFixture)
		if !bytes.Equal(want,r.Data) { t.Fatal("binary payload mismatch") }
		after,_,err:=c.Read(name,"all",0,0)
		// Bind can return immediately before its prompt, so only the first
		// operation may encounter a final pre-operation history suffix.
		if err!=nil || (size!=0 && before!=after) || strings.Contains(after,r.OperationID) { t.Fatal("private exchange leaked into terminal history") }
	}
	if _,err:=c.MachineProbe(name,MaxMachinePayload+1,5,ShellGuard{}); err==nil { t.Fatal("oversize request accepted") }
	if _,err:=c.MachineProbe(name,10,5,ShellGuard{Context:"stale"}); err==nil { t.Fatal("wrong context accepted") }
	task,err:=c.StartTask(name,"sleep 1; printf ordinary",5,ShellGuard{})
	if err!=nil { t.Fatal(err) }
	if _,err:=c.MachineProbe(name,10,5,ShellGuard{}); err==nil { t.Fatal("machine operation admitted during active task") }
	if st:=waitTaskState(t,c,task.ID); st.State!="completed" { t.Fatalf("ordinary task failed: %+v",st) }
	child,err:=c.EnterContext(name,"shell","",false,5)
	if err!=nil { t.Fatal(err) }
	r,err:=c.MachineProbe(name,256,10,ShellGuard{Context:child.Token})
	if err!=nil || r.ContextGeneration!=child.Generation { t.Fatalf("nested probe: %v",err) }
	parent,err:=c.LeaveContext(name,5)
	if err!=nil || parent.Token!=initial.Token { t.Fatalf("parent restoration: %+v %v",parent,err) }
	if _,err:=c.MachineProbe(name,10,5,ShellGuard{Context:child.Token}); err==nil { t.Fatal("stale child accepted") }
	out,err:=c.ShellExec(name,"printf healthy",5)
	if err!=nil || out.Output!="healthy" { t.Fatalf("normal execution after probe: %+v %v",out,err) }
}

func TestMachineTimeoutSuppressesLateOutput(t *testing.T) {
	host,user:=managedIdentity(t)
	dir:=privateTestDir(t)
	s,err:=NewServer(WithSocketDir(dir),WithStorage(NewMemoryStorage(1024*1024)))
	if err!=nil { t.Fatal(err) }
	done:=make(chan error,1)
	go func(){ done<-s.Start() }()
	defer func(){ s.Shutdown(); select { case <-done: case <-time.After(3*time.Second): t.Error("shutdown timeout") } }()
	c:=NewClientWithSocketPath(s.socketPath())
	deadline:=time.Now().Add(3*time.Second)
	for !c.Ping() {
		if time.Now().After(deadline) { t.Fatal("daemon start timeout") }
		time.Sleep(20*time.Millisecond)
	}
	name:="machine-timeout"
	st:=createManaged(t,c,name,host,user,"")
	waitManagedPrompt(t,c,name,st)
	if _,err:=c.BindContext(name,5); err!=nil { t.Fatal(err) }
	id,err:=newFrameID()
	if err!=nil { t.Fatal(err) }
	// Deliberately slow producer is available only through the internal test
	// primitive. Public machine-probe accepts no arbitrary producer.
	r:=s.runMachine(Request{Name:name,TimeoutSec:1},id,"sleep 2; builtin printf private-late-fixture")
	if r.Success { t.Fatal("timeout accepted") }
	time.Sleep(1500*time.Millisecond)
	history,_,err:=c.Read(name,"all",0,0)
	if err!=nil || strings.Contains(history,id) || strings.Contains(history,"private-late-fixture") || strings.Contains(history,base64.StdEncoding.EncodeToString([]byte("private-late-fixture"))) {
		t.Fatal("late private output leaked")
	}
	ctx,err:=c.ManagedContext(name)
	if err!=nil || ctx.State!="uncertain" || ctx.UncertainReason!="machine_uncertain" { t.Fatalf("unexpected context: %+v %v",ctx,err) }
	if _,err:=c.MachineProbe(name,1,5,ShellGuard{}); err==nil { t.Fatal("quarantined machine operation accepted") }
	if _,err:=c.ShellExec(name,"true",5); err==nil { t.Fatal("quarantined shell execution accepted") }
	s.mu.Lock()
	h:=s.handles[name]
	suppressed:=h.privateMode && h.privateFrame==nil
	s.mu.Unlock()
	if !suppressed { t.Fatal("private suppression was not latched") }
}

func TestMachineProducerChecksum(t *testing.T) {
	// The expected digest must be derived from binary bytes, not from the
	// textual base64 representation.
	r,err:=decodeMachine("x",ShellResult{Completed:true,Output:machineTestWire("x",[]byte{0,255,13,10})})
	digest:=sha256.Sum256([]byte{0,255,13,10})
	if err!=nil || r.SHA256!=hex.EncodeToString(digest[:]) { t.Fatal("incorrect digest") }
}
