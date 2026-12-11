package daemon

import (
	"bytes"
	"testing"
	"time"
)

func TestRollingFrameCapture(t *testing.T) {
	f:=newFrameCapture("ring",7)
	f.rolling=true
	f.feed([]byte("\x1ering:B\x1f"))
	var all []byte
	for _,data:=range []string{"abc","defgh","ijkl","mnopqrstuvwxyz","012","3456789"} {
		all=append(all,[]byte(data)...)
		f.feed([]byte(data))
		start:=max(0,len(all)-7)
		if f.outputStart()!=int64(start) || f.outputEnd()!=int64(len(all)) || len(f.output)>7 {
			t.Fatalf("window for %q: %d..%d, retained %d",all,f.outputStart(),f.outputEnd(),len(f.output))
		}
		for i:=start;i<=len(all);i++ {
			for j:=i;j<=len(all);j++ {
				if got:=f.page(int64(i),int64(j)); !bytes.Equal(got,all[i:j]) {
					t.Fatalf("page %d..%d got %q want %q",i,j,got,all[i:j])
				}
			}
		}
	}
	f.feed([]byte("\x1ering:E:7\x1fignored"))
	r:=f.result()
	if !r.Completed || r.ExitCode!=7 || !r.OutputTruncated || r.Output!=string(all[len(all)-7:]) || r.DroppedBytes!=int64(len(all)-7) {
		t.Fatalf("final frame: %+v",r)
	}
}

func TestTaskOutputReaderLoss(t *testing.T) {
	s,err:=NewServer(WithSocketDir(privateTestDir(t)))
	if err!=nil { t.Fatal(err) }
	f:=newFrameCapture("sample",5)
	f.rolling=true
	f.feed([]byte("\x1esample:B\x1fabcdefgh"))
	s.tasks["sample"]=&taskRecord{status:TaskStatus{ID:"sample",State:"running",AcceptedAt:time.Now()},capture:f}
	resp:=s.handleTask(Request{Action:"task-output",TaskID:"sample",Offset:0})
	p,ok:=resp.Data.(TaskOutput)
	if !resp.Success || !ok || p.StartOffset!=3 || p.NextOffset!=8 || p.LostBytes!=3 || string(p.Data)!="defgh" {
		t.Fatalf("slow reader: %+v",resp)
	}
	f.feed([]byte("ijk"))
	resp=s.handleTask(Request{Action:"task-output",TaskID:"sample",Offset:8})
	p,ok=resp.Data.(TaskOutput)
	if !resp.Success || !ok || p.StartOffset!=8 || p.NextOffset!=11 || p.LostBytes!=0 || string(p.Data)!="ijk" {
		t.Fatalf("fast reader: %+v",resp)
	}
	resp=s.handleTask(Request{Action:"task-output",TaskID:"sample",Offset:3})
	p,ok=resp.Data.(TaskOutput)
	if !resp.Success || !ok || p.StartOffset!=6 || p.NextOffset!=11 || p.LostBytes!=3 || string(p.Data)!="ghijk" {
		t.Fatalf("lagging reader: %+v",resp)
	}
	if resp=s.handleTask(Request{Action:"task-output",TaskID:"sample",Offset:12}); resp.Success { t.Fatal("future offset accepted") }
}

func TestExtendedTaskDeadline(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	initial:=createManaged(t,c,"long-deadline",host,user,"")
	waitManagedPrompt(t,c,"long-deadline",initial)
	if _,err:=c.BindContext("long-deadline",5); err!=nil { t.Fatal(err) }
	if _,err:=c.StartTask("long-deadline","true",86401,ShellGuard{}); err==nil { t.Fatal("over-limit deadline accepted") }
	task,err:=c.StartTask("long-deadline","printf long",86400,ShellGuard{})
	if err!=nil || task.TimeoutSec!=86400 { t.Fatalf("long deadline: %+v %v",task,err) }
	status:=waitTaskState(t,c,task.ID)
	if status.State!="completed" || status.ExitCode==nil || *status.ExitCode!=0 { t.Fatalf("completion: %+v",status) }
}
