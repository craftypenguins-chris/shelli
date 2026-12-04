package daemon

import (
	"strings"
	"testing"
	"time"
)

func waitTaskState(t *testing.T,c *Client,id string) TaskStatus {
	t.Helper()
	deadline:=time.Now().Add(10*time.Second)
	for {
		status,err:=c.TaskStatus(id)
		if err!=nil { t.Fatal(err) }
		if !taskActive(status.State) { return status }
		if time.Now().After(deadline) { t.Fatalf("task not finished: %+v",status) }
		time.Sleep(50*time.Millisecond)
	}
}

func TestDetachedTaskLifecycle(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	for _,name:=range []string{"task-a","task-b"} {
		s:=createManaged(t,c,name,host,user,"")
		if _,err:=c.StartTask(name,"true",5,ShellGuard{}); err==nil { t.Fatal("unbound task accepted") }
		waitManagedPrompt(t,c,name,s)
		if _,err:=c.BindContext(name,5); err!=nil { t.Fatal(err) }
	}
	a,_:=c.ManagedContext("task-a")
	b,_:=c.ManagedContext("task-b")
	if _,err:=c.StartTask("task-a","true",5,ShellGuard{Context:b.Token}); err==nil { t.Fatal("wrong context accepted") }
	task,err:=c.StartTask("task-a","cd /; export TASK_STATE=preserved; printf first; sleep 3; printf last; false",10,ShellGuard{Context:a.Token})
	if err!=nil || task.State!="starting" || task.InstanceID!=a.InstanceID || task.ContextGeneration!=a.Generation { t.Fatalf("acceptance: %+v %v",task,err) }
	if _,err:=c.StartTask("task-a","true",5,ShellGuard{}); err==nil { t.Fatal("second task accepted") }
	if _,err:=c.ShellExec("task-a","true",5); err==nil { t.Fatal("sync exec accepted during task") }
	if _,err:=c.EnterContext("task-a","shell","",false,5); err==nil { t.Fatal("transition accepted during task") }
	if err:=c.Kill("task-a"); err==nil { t.Fatal("kill accepted during task") }
	other,err:=c.StartTask("task-b","printf other",5,ShellGuard{})
	if err!=nil { t.Fatal(err) }
	if status:=waitTaskState(t,c,other.ID); status.State!="completed" || status.ExitCode==nil || *status.ExitCode!=0 { t.Fatalf("other: %+v",status) }
	deadline:=time.Now().Add(2*time.Second)
	for {
		page,err:=c.TaskOutput(task.ID,0)
		if err!=nil { t.Fatal(err) }
		if string(page.Data)=="first" && taskActive(page.Status.State) { break }
		if time.Now().After(deadline) { t.Fatalf("live output missing: %+v",page) }
		time.Sleep(50*time.Millisecond)
	}
	status:=waitTaskState(t,c,task.ID)
	if status.State!="completed" || status.ExitCode==nil || *status.ExitCode!=1 { t.Fatalf("remote nonzero: %+v",status) }
	for i:=0;i<2;i++ {
		page,err:=c.TaskOutput(task.ID,0)
		if err!=nil || string(page.Data)!="firstlast" || page.NextOffset!=9 { t.Fatalf("observer %d: %+v %v",i,page,err) }
	}
	r,err:=c.ShellExec("task-a","printf '%s:%s' \"$PWD\" \"$TASK_STATE\"",5)
	if err!=nil || r.Output!="/:preserved" { t.Fatalf("state not preserved: %+v %v",r,err) }
	items,err:=c.ListTasks("task-a")
	if err!=nil || len(items)!=1 || items[0].ID!=task.ID { t.Fatalf("list: %+v %v",items,err) }
	bad,err:=c.StartTask("task-a","printf partial; sleep 5",1,ShellGuard{})
	if err!=nil { t.Fatal(err) }
	status=waitTaskState(t,c,bad.ID)
	if status.State!="unknown" || status.ExitCode!=nil || !strings.Contains(status.Error,"uncertain") { t.Fatalf("timeout: %+v",status) }
	if _,err:=c.StartTask("task-a","true",5,ShellGuard{}); err==nil { t.Fatal("quarantined task accepted") }
}

func TestTaskMetadataRecovery(t *testing.T) {
	dir:=privateTestDir(t)
	s,err:=NewServer(WithSocketDir(dir))
	if err!=nil { t.Fatal(err) }
	if err:=s.loadTasksLocked(); err!=nil { t.Fatal(err) }
	id:="0123456789abcdef0123456789abcdef"
	record:=&taskRecord{status:TaskStatus{ID:id,Session:"test",State:"starting",AcceptedAt:time.Now()},capture:newFrameCapture(id,64),done:make(chan struct{})}
	if err:=s.saveTaskLocked(record); err!=nil { t.Fatal(err) }
	other,err:=NewServer(WithSocketDir(dir))
	if err!=nil { t.Fatal(err) }
	if err:=other.loadTasksLocked(); err!=nil { t.Fatal(err) }
	got:=other.tasks[id].snapshot()
	if got.State!="unknown" || got.OutputAvailable || got.ExitCode!=nil || got.FinishedAt==nil { t.Fatalf("recovery: %+v",got) }
	if resp:=other.handleTask(Request{Action:"task-output",TaskID:id}); resp.Success { t.Fatal("invented output after restart") }
}
