package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const taskRetention = time.Hour
const maxTaskRecords = 32

var taskIDPattern = regexp.MustCompile("^[a-f0-9]{32}$")

// Task records are bound to a verified session instance and generation.
// Commands, tokens and output are not written to task metadata.
type TaskStatus struct {
	ID string `json:"task_id"`
	Session string `json:"session"`
	InstanceID string `json:"instance_id"`
	ContextGeneration int `json:"context_generation"`
	Hostname string `json:"hostname"`
	User string `json:"user"`
	State string `json:"state"`
	AcceptedAt time.Time `json:"accepted_at"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	TimeoutSec int `json:"timeout_seconds"`
	ExitCode *int `json:"exit_code,omitempty"`
	GuardRejected bool `json:"guard_rejected,omitempty"`
	Error string `json:"error,omitempty"`
	OutputBytes int64 `json:"output_bytes"`
	OutputStart int64 `json:"output_start"`
	OutputEnd int64 `json:"output_end"`
	DroppedBytes int64 `json:"dropped_bytes"`
	OutputAvailable bool `json:"output_available"`
	PersistenceFailed bool `json:"persistence_failed,omitempty"`
	Interactive bool `json:"interactive,omitempty"`
	InputReady bool `json:"input_ready,omitempty"`
	InputSequence int64 `json:"input_sequence,omitempty"`
	CancelRequested bool `json:"cancel_requested,omitempty"`
	ContextVerified bool `json:"context_verified,omitempty"`
}

type taskRecord struct {
	status TaskStatus
	capture *frameCapture
	done chan struct{}
	inputConsumed int64
	inputSent,controlClosed,controlFailed bool
	cancelDeadline time.Time
}

func taskActive(state string) bool { return state=="starting" || state=="running" }

func (t *taskRecord) snapshot() TaskStatus {
	status:=t.status
	status.InputReady=false
	if t.capture!=nil {
		status.OutputAvailable=true
		status.OutputBytes=int64(len(t.capture.output))
		status.DroppedBytes=t.capture.dropped
		status.OutputStart=t.capture.outputStart()
		status.OutputEnd=t.capture.outputEnd()
		status.InputSequence=t.capture.inputSequence
		status.InputReady=status.Interactive && status.State=="running" && t.capture.admitted && t.capture.inputPending && !t.capture.done && !t.controlClosed && t.capture.inputSequence>t.inputConsumed
	}
	return status
}

func (s *Server) taskDir() string { return filepath.Join(s.socketDir,"tasks") }

func (s *Server) saveTaskLocked(t *taskRecord) error {
	// Atomic replacement: after a crash either the old or the new metadata
	// remains. The private directory belongs to the daemon UID.
	path:=filepath.Join(s.taskDir(),t.status.ID+".json")
	if f,err:=OpenPrivateFile(path,os.O_RDONLY); err==nil { f.Close() } else if !os.IsNotExist(err) { return err }
	data,err:=json.Marshal(t.snapshot())
	if err!=nil { return err }
	f,err:=os.CreateTemp(s.taskDir(),".task-")
	if err!=nil { return err }
	defer os.Remove(f.Name())
	if _,err=f.Write(data); err!=nil { f.Close(); return err }
	if err=f.Sync(); err!=nil { f.Close(); return err }
	if err=f.Close(); err!=nil { return err }
	if err=os.Rename(f.Name(),path); err!=nil { return err }
	dir,err:=os.Open(s.taskDir())
	if err!=nil { return err }
	defer dir.Close()
	return dir.Sync()
}

func (s *Server) persistTaskLocked(t *taskRecord) {
	if err:=s.saveTaskLocked(t); err!=nil { t.status.PersistenceFailed=true }
}

func (s *Server) loadTasksLocked() error {
	if err:=EnsurePrivateDir(s.taskDir()); err!=nil { return err }
	entries,err:=os.ReadDir(s.taskDir())
	if err!=nil { return err }
	for _,entry:=range entries {
		name:=entry.Name()
		if !strings.HasSuffix(name,".json") { continue }
		id:=strings.TrimSuffix(name,".json")
		if !taskIDPattern.MatchString(id) { return fmt.Errorf("invalid task metadata filename %s",name) }
		data,err:=readPrivateFile(filepath.Join(s.taskDir(),name))
		if err!=nil { return err }
		var status TaskStatus
		if err=json.Unmarshal(data,&status); err!=nil { return err }
		if status.ID!=id { return fmt.Errorf("task metadata ID mismatch") }
		switch status.State {
		case "starting","running","completed","rejected","unknown","failed","interrupted":
		default: return fmt.Errorf("invalid task state %s",status.State)
		}
		status.OutputAvailable=false
		status.InputReady=false
		// Older records used first-N retention and had no absolute offsets.
		if status.OutputEnd==0 && status.OutputBytes>0 { status.OutputEnd=status.OutputBytes }
		t:=&taskRecord{status:status,done:make(chan struct{})}
		if taskActive(status.State) {
			now:=time.Now()
			t.status.State="unknown"; t.status.FinishedAt=&now
			t.status.ExitCode=nil; t.status.Error="daemon restarted before completion was recorded; remote outcome unknown"
			s.persistTaskLocked(t)
		}
		close(t.done)
		s.tasks[id]=t
	}
	s.pruneTasksLocked(time.Now(),maxTaskRecords)
	return nil
}

// Only terminal records are evicted. Keep the newest 32 for up to an hour.
func (s *Server) pruneTasksLocked(now time.Time,limit int) {
	var terminal []*taskRecord
	for _,t:=range s.tasks { if !taskActive(t.status.State) { terminal=append(terminal,t) } }
	sort.Slice(terminal,func(i,j int)bool{return terminal[i].status.AcceptedAt.Before(terminal[j].status.AcceptedAt)})
	for _,t:=range terminal {
		if len(s.tasks)<=limit && (t.status.FinishedAt==nil || now.Sub(*t.status.FinishedAt)<taskRetention) { continue }
		if err:=os.Remove(filepath.Join(s.taskDir(),t.status.ID+".json")); err!=nil && !os.IsNotExist(err) { continue }
		delete(s.tasks,t.status.ID)
	}
}

func (s *Server) reserveTaskLocked(h *sessionHandle,id string,capture *frameCapture,timeout int,interactive bool) (*taskRecord,error) {
	s.pruneTasksLocked(time.Now(),maxTaskRecords-1)
	if len(s.tasks)>=maxTaskRecords { return nil,fmt.Errorf("task capacity reached; wait for active tasks") }
	capture.rolling=true
	capture.taskControl=true
	m:=h.managed
	current:=m.stack[len(m.stack)-1]
	t:=&taskRecord{status:TaskStatus{ID:id,Session:h.name,InstanceID:m.instance,ContextGeneration:m.generation,
		Hostname:current.Hostname,User:current.User,State:"starting",AcceptedAt:time.Now(),TimeoutSec:timeout,OutputAvailable:true,Interactive:interactive},capture:capture,done:make(chan struct{})}
	// A durable accepted record must exist before any remote command is sent.
	if err:=s.saveTaskLocked(t); err!=nil { return nil,fmt.Errorf("persist task acceptance: %w",err) }
	s.tasks[id]=t
	h.activeTask=id
	s.auditLocked(h,"task_start","accepted")
	return t,nil
}

func (s *Server) finishTaskLocked(h *sessionHandle,t *taskRecord,resp Response,admitted bool) {
	if !taskActive(t.status.State) { return }
	now:=time.Now()
	t.status.FinishedAt=&now
	t.status.State="unknown"
	t.status.Error=resp.Error
	if result,ok:=resp.Data.(ShellResult); ok && result.Completed && resp.Success {
		code:=result.ExitCode
		t.status.ExitCode=&code
		t.status.GuardRejected=result.GuardRejected
		t.status.State="completed"
		if result.GuardRejected { t.status.State="rejected" }
	} else if resp.Success && t.status.CancelRequested && t.status.ContextVerified {
		t.status.State="interrupted"
	} else if !admitted {
		t.status.State="rejected"
	}
	t.controlClosed=true
	t.status=t.snapshot()
	s.persistTaskLocked(t)
	s.auditLocked(h,"task_finish",t.status.State)
	if h.activeTask==t.status.ID { h.activeTask="" }
	close(t.done)
}

func (s *Server) shutdownTasksLocked() {
	for _,t:=range s.tasks {
		if !taskActive(t.status.State) { continue }
		now:=time.Now()
		t.status.FinishedAt=&now; t.status.State="unknown"
		t.status.Error="daemon shutdown before completion was recorded; remote outcome unknown"
		t.status=t.snapshot()
		s.persistTaskLocked(t)
		close(t.done)
	}
}

type TaskOutput struct {
	Status TaskStatus `json:"status"`
	Data []byte `json:"data"`
	NextOffset int64 `json:"next_offset"`
	StartOffset int64 `json:"start_offset"`
	LostBytes int64 `json:"lost_bytes"`
}

func (s *Server) handleTask(req Request) Response {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneTasksLocked(time.Now(),maxTaskRecords)
	if req.Action=="task-list" {
		items:=make([]TaskStatus,0,len(s.tasks))
		for _,t:=range s.tasks { if req.Name=="" || t.status.Session==req.Name { items=append(items,t.snapshot()) } }
		sort.Slice(items,func(i,j int)bool{return items[i].AcceptedAt.Before(items[j].AcceptedAt)})
		return Response{Success:true,Data:items}
	}
	t:=s.tasks[req.TaskID]
	if t==nil { return Response{Error:"task not found (expired, evicted or unknown ID)"} }
	if req.Action=="task-status" { return Response{Success:true,Data:t.snapshot()} }
	if req.Action=="task-output" {
		if t.capture==nil { return Response{Error:"task output unavailable after daemon restart; terminal history may still exist"} }
		start,end:=t.capture.outputStart(),t.capture.outputEnd()
		if req.Offset<0 || req.Offset>end { return Response{Error:"invalid task output offset"} }
		actual:=max(req.Offset,start)
		next:=actual+min(int64(256*1024),end-actual)
		data:=t.capture.page(actual,next)
		return Response{Success:true,Data:TaskOutput{Status:t.snapshot(),Data:data,NextOffset:next,StartOffset:actual,LostBytes:actual-req.Offset}}
	}
	return Response{Error:"unknown task action"}
}

func decodeTask[T any](resp *Response,err error) (T,error) {
	var result T
	if err!=nil { return result,err }
	if !resp.Success { return result,fmt.Errorf("%s",resp.Error) }
	b,err:=json.Marshal(resp.Data)
	if err!=nil { return result,err }
	err=json.Unmarshal(b,&result)
	return result,err
}

func (c *Client) StartTask(name,input string,timeout int,guard ShellGuard) (TaskStatus,error) {
	action:="task-start"; if timeout==0 { action+="-default" }
	return decodeTask[TaskStatus](c.send(Request{Action:action,Name:name,Input:input,TimeoutSec:timeout,ExpectHost:guard.Host,ExpectUser:guard.User,ExpectContext:guard.Context}))
}

func (c *Client) ListTasks(session string) ([]TaskStatus,error) {
	return decodeTask[[]TaskStatus](c.send(Request{Action:"task-list",Name:session}))
}

func (c *Client) TaskStatus(id string) (TaskStatus,error) {
	return decodeTask[TaskStatus](c.send(Request{Action:"task-status",TaskID:id}))
}

func (c *Client) TaskOutput(id string,offset int64) (TaskOutput,error) {
	return decodeTask[TaskOutput](c.send(Request{Action:"task-output",TaskID:id,Offset:offset}))
}
