package daemon

import (
	"strings"
	"testing"
	"time"
)

func waitInputRequest(t *testing.T,c *Client,id string,seq int64) TaskStatus {
	t.Helper()
	deadline:=time.Now().Add(5*time.Second)
	for {
		st,err:=c.TaskStatus(id)
		if err!=nil { t.Fatal(err) }
		if st.InputReady && st.InputSequence==seq { return st }
		if !taskActive(st.State) || time.Now().After(deadline) { t.Fatalf("input request %d not observed: %+v",seq,st) }
		time.Sleep(20*time.Millisecond)
	}
}

func waitTaskText(t *testing.T,c *Client,id,marker string) {
	t.Helper()
	deadline:=time.Now().Add(5*time.Second)
	for {
		page,err:=c.TaskOutput(id,0)
		if err!=nil { t.Fatal(err) }
		if strings.Contains(string(page.Data),marker) && taskActive(page.Status.State) { return }
		if !taskActive(page.Status.State) || time.Now().After(deadline) { t.Fatalf("task output missing %q: %+v",marker,page.Status) }
		time.Sleep(20*time.Millisecond)
	}
}

func TestTaskControlMarkers(t *testing.T) {
	f:=newFrameCapture("x",1024)
	f.taskControl=true
	raw:="\x1ex:B\x1f\x1ex:I\x1f\x1ex:A\x1f\x1ex:I\x1fhello\x1ex:J\x1f\x1ex:I\x1f"
	for _,b:=range []byte(raw) { f.feed([]byte{b}) }
	if !f.admitted || f.inputSequence!=2 || !f.inputPending || string(f.output)!="\x1ex:I\x1fhello" { t.Fatalf("marker parsing: %+v",f) }
	f.feed([]byte("\x1ex:J\x1f\x1ex:E:0\x1f"))
	if f.inputPending || !f.done || f.exitCode!=0 { t.Fatalf("completion: %+v",f) }
}

func TestManagedTaskControl(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	st:=createManaged(t,c,"control-test",host,user,"")
	waitManagedPrompt(t,c,"control-test",st)
	initial,err:=c.BindContext("control-test",5)
	if err!=nil { t.Fatal(err) }
	task,err:=c.StartInteractiveTask("control-test","shelli_read && printf 'answer1=<%s>' \"$REPLY\" && shelli_read && printf 'answer2=<%s>' \"$REPLY\"",20,ShellGuard{})
	if err!=nil { t.Fatal(err) }
	waitInputRequest(t,c,task.ID,1)
	if _,err=c.InputTask(task.ID,2,"wrong"); err==nil { t.Fatal("wrong sequence accepted") }
	if _,err=c.InputTask(task.ID,1,"bad\nline"); err==nil { t.Fatal("control characters accepted") }
	literal:="a; $(printf nope) # \\ text"
	if _,err=c.InputTask(task.ID,1,literal); err!=nil { t.Fatal(err) }
	waitInputRequest(t,c,task.ID,2)
	if _,err=c.InputTask(task.ID,1,"stale"); err==nil { t.Fatal("stale input accepted") }
	if _,err=c.InputTask(task.ID,2,""); err!=nil { t.Fatal(err) }
	got:=waitTaskState(t,c,task.ID)
	if got.State!="completed" || got.ExitCode==nil || *got.ExitCode!=0 || !got.ContextVerified { t.Fatalf("interactive completion: %+v",got) }
	page,err:=c.TaskOutput(task.ID,0)
	if err!=nil || !strings.Contains(string(page.Data),"answer1=<"+literal+">") || !strings.Contains(string(page.Data),"answer2=<>") { t.Fatalf("input result: %q %v",page.Data,err) }

	cancel,err:=c.StartTask("control-test","printf cancel-ready; sleep 30 && printf SHOULD_NOT_RUN",30,ShellGuard{})
	if err!=nil { t.Fatal(err) }
	waitTaskText(t,c,cancel.ID,"cancel-ready")
	if _,err=c.InputTask(cancel.ID,1,"no"); err==nil { t.Fatal("ordinary task accepted text") }
	if _,err=c.CancelTask(task.ID); err==nil { t.Fatal("completed task accepted cancel") }
	if _,err=c.CancelTask(cancel.ID); err!=nil { t.Fatal(err) }
	got=waitTaskState(t,c,cancel.ID)
	if !got.CancelRequested || !got.ContextVerified || (got.State!="completed" && got.State!="interrupted") { t.Fatalf("interrupt outcome: %+v",got) }
	page,err=c.TaskOutput(cancel.ID,0)
	if err!=nil || strings.Contains(string(page.Data),"SHOULD_NOT_RUN") { t.Fatalf("interrupt output: %q %v",page.Data,err) }
	current,err:=c.ManagedContext("control-test")
	if err!=nil || current.State!="ready" || current.Token!=initial.Token || current.Generation!=initial.Generation { t.Fatalf("context after cancel: %+v %v",current,err) }
	result,err:=c.ShellExec("control-test","printf healthy",5)
	if err!=nil || result.Output!="healthy" || result.ExitCode!=0 { t.Fatalf("post-cancel execution: %+v %v",result,err) }
}

func TestIgnoredTaskInterruptQuarantines(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	st:=createManaged(t,c,"ignored-int",host,user,"")
	waitManagedPrompt(t,c,"ignored-int",st)
	if _,err:=c.BindContext("ignored-int",5); err!=nil { t.Fatal(err) }
	task,err:=c.StartTask("ignored-int","(trap '' INT; printf ignoring-interrupt; sleep 4)",2,ShellGuard{})
	if err!=nil { t.Fatal(err) }
	waitTaskText(t,c,task.ID,"ignoring-interrupt")
	if _,err=c.CancelTask(task.ID); err!=nil { t.Fatal(err) }
	got:=waitTaskState(t,c,task.ID)
	if got.State!="unknown" || got.ExitCode!=nil || got.ContextVerified { t.Fatalf("unverified interrupt: %+v",got) }
	ctx,err:=c.ManagedContext("ignored-int")
	if err!=nil || ctx.State!="uncertain" { t.Fatalf("session not quarantined: %+v %v",ctx,err) }
	if _,err=c.ShellExec("ignored-int","printf MUST_NOT_RUN",5); err==nil { t.Fatal("quarantined session accepted execution") }
}
