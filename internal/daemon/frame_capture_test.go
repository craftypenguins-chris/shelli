package daemon

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestIncrementalFrameEverySplit(t *testing.T) {
	id:="test-frame"
	prefix:="\x1e"+id+":"
	// Include echoed syntax, other nonces and malformed markers.
	payload:="hello\r\n\x1eother:E:0\x1f"+prefix+"E:999\x1f"+prefix+"R:0\x1f"+"world"
	raw:=[]byte("echo \\036test-frame:B\\037\r\n"+prefix+"B\x1f"+payload+prefix+"E:42\x1fnoise")
	for i:=0;i<=len(raw);i++ {
		f:=newFrameCapture(id,4096)
		f.feed(raw[:i]); f.feed(raw[i:])
		r:=f.result()
		if !r.Completed || r.ExitCode!=42 || r.Output!=payload || r.GuardRejected || r.OutputTruncated {
			t.Fatalf("split %d: %+v",i,r)
		}
	}
	f:=newFrameCapture(id,4096)
	for _,b:=range raw { f.feed([]byte{b}) }
	if r:=f.result(); !r.Completed || r.Output!=payload { t.Fatalf("single byte feed: %+v",r) }
}

func TestIncrementalFrameBoundAndRejection(t *testing.T) {
	f:=newFrameCapture("x",16)
	f.feed([]byte("\x1ex:B\x1f"))
	for i:=0;i<100;i++ { f.feed(bytes.Repeat([]byte("a"),4096)) }
	f.feed([]byte("\x1ex:E:0\x1f"))
	r:=f.result()
	if !r.Completed || !r.OutputTruncated || len(r.Output)!=16 || r.DroppedBytes!=409600-16 { t.Fatalf("bounded capture: %+v",r) }
	f=newFrameCapture("y",32)
	f.feed([]byte("\x1ey:R:125\x1f"))
	if f.done { t.Fatal("completion before start accepted") }
	f.feed([]byte("\x1ey:B\x1f\x1ey:R:125\x1f"))
	if r=f.result(); !r.Completed || !r.GuardRejected || r.ExitCode!=125 || r.Output!="" { t.Fatalf("rejection: %+v",r) }
}

func TestFramedCompletionSurvivesHistoryEviction(t *testing.T) {
	// The daemon's retained terminal history is much smaller than the output.
	host,user:=managedIdentity(t)
	storage:=NewMemoryStorage(128)
	dir:=privateTestDir(t)
	s,err:=NewServer(WithStorage(storage),WithSocketDir(dir))
	if err!=nil { t.Fatal(err) }
	done:=make(chan error,1)
	go func(){ done<-s.Start() }()
	defer func(){ s.Shutdown(); select { case <-done: case <-time.After(3*time.Second): t.Error("shutdown timeout") } }()
	c:=NewClientWithSocketPath(s.socketPath())
	deadline:=time.Now().Add(3*time.Second)
	for !c.Ping() { if time.Now().After(deadline) { t.Fatal("daemon did not start") }; time.Sleep(20*time.Millisecond) }
	status:=createManaged(t,c,"tiny-history",host,user,"")
	waitManagedPrompt(t,c,"tiny-history",status)
	initial,err:=c.BindContext("tiny-history",5)
	if err!=nil { t.Fatal(err) }
	r,err:=c.ShellExec("tiny-history","printf '%04096d' 0; false",5)
	if err!=nil || r.ExitCode!=1 || len(r.Output)!=4096 || strings.Trim(r.Output,"0")!="" { t.Fatalf("frame length/status: %+v %v",r,err) }
	child,err:=c.EnterContext("tiny-history","shell","",false,10)
	if err!=nil || child.Depth!=1 { t.Fatalf("enter: %+v %v",child,err) }
	r,err=c.ShellExec("tiny-history","printf '%04096d' 0",5)
	if err!=nil || len(r.Output)!=4096 { t.Fatalf("child output: %v",err) }
	parent,err:=c.LeaveContext("tiny-history",10)
	if err!=nil || parent.Token!=initial.Token { t.Fatalf("leave: %+v %v",parent,err) }
}
