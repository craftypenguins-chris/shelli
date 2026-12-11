package daemon

import (
	"encoding/hex"
	"fmt"
	"time"
)

const taskCancelGrace = 10*time.Second

// Cooperative input is deliberately not arbitrary PTY input. A reply is a
// comment-prefixed hex line, including the task nonce and request sequence.
// The helper runs in a subshell, leaving persistent shell functions and
// variables alone. This is not a sandbox against arbitrary shell code.
func interactiveTaskCommand(id,input string) string {
	helper:=fmt.Sprintf(" _shelli_seq=0; shelli_read() { local _line _hex _pair _byte; REPLY=; ((_shelli_seq+=1)); builtin printf '\\036%s:I\\037'; if IFS= builtin read -r _line; then builtin printf '\\036%s:J\\037'; else builtin printf '\\036%s:J\\037'; return 1; fi; [[ $_line == \"#shelli-%s:$_shelli_seq:\"* ]] || return 2; _hex=${_line#*:*:}; [[ $_hex =~ ^([0-9a-f]{2})*$ ]] || return 2; while [[ -n $_hex ]]; do _pair=${_hex:0:2}; _hex=${_hex:2}; builtin printf -v _byte '%%b' \"\\\\x$_pair\"; REPLY+=$_byte; done; }; ",id,id,id,id)
	return "( "+helper+input+"\n)"
}

// A follows successful same-frame guard verification. B precedes it and
// must never authorize task control.
func taskShellFrame(id,input string,guard ShellGuard,interactive bool) string {
	if interactive { input="builtin shopt -s interactive_comments; "+interactiveTaskCommand(id,input) }
	input=fmt.Sprintf("builtin printf '\\036%s:A\\037'; ",id)+input
	return guardedShellFrame(id,input,guard)
}

func (s *Server) handleTaskControl(req Request) Response {
	s.mu.Lock()
	defer s.mu.Unlock()
	t:=s.tasks[req.TaskID]
	if t==nil { return Response{Error:"task not found"} }
	h:=s.handles[t.status.Session]
	if s.stopping || h==nil || h.managed==nil || h.state!=StateRunning || h.pty==nil ||
		!h.agentBusy || h.activeTask!=t.status.ID || h.managed.instance!=t.status.InstanceID ||
		h.managed.generation!=t.status.ContextGeneration || h.agentPoisoned || childEnded(h.managed) ||
		t.capture==nil || h.frames[t.status.ID]!=t.capture || t.capture.done || t.controlClosed ||
		t.status.State!="running" || !t.capture.admitted || managedPromptReady(h.terminalTail,h.managed.prompt) {
		return Response{Error:"task does not own an active verified execution context"}
	}
	input:=req.Input
	cancel:=req.Action=="task-cancel"
	if cancel {
		input="\x03"
	} else {
		if s.operationPolicy().DenyInteractive { return s.denyPolicyLocked(h,"interactive_denied") }
		s.refreshManagedLocked(h,time.Now())
		if h.managed.expiryReason!="" { return Response{Error:"privilege expired; new task input denied"} }
		if !t.status.Interactive || !t.capture.inputPending || t.capture.inputSequence==0 || t.capture.inputSequence<=t.inputConsumed ||
			req.InputSequence!=t.capture.inputSequence {
			return Response{Error:"no matching pending cooperative input request; inspect task status"}
		}
		if len(input)>512 { return Response{Error:"input exceeds 512 printable ASCII bytes"} }
		for _,b:=range []byte(input) {
			if b<32 || b>126 { return Response{Error:"only printable ASCII input is supported; no control bytes or embedded newlines"} }
		}
		if !s.admitAuditLocked(h,"task_input") { return Response{Error:"required admission audit unavailable"} }
		input=fmt.Sprintf("#shelli-%s:%d:%s\n",t.status.ID,req.InputSequence,hex.EncodeToString([]byte(input)))
		t.inputConsumed=t.capture.inputSequence
	}
	// Lock prevents local lease release/new dispatch during this short
	// bounded write. Remote exit before delivery remains possible.
	if cancel {
		t.status.CancelRequested=true
		t.cancelDeadline=time.Now().Add(taskCancelGrace)
		t.controlClosed=true
	} else {
		t.inputSent=true
	}
	event:="task_input"
	if cancel { event="task_cancel" }
	if err:=writeTaskControl(h.pty.File(),input); err!=nil {
		t.controlClosed=true
		t.controlFailed=true
		s.auditLocked(h,event,"write_uncertain")
		return Response{Error:"task control delivery uncertain; session will be quarantined"}
	}
	s.auditLocked(h,event,"sent")
	return Response{Success:true,Data:t.snapshot()}
}

// Keep the lease while verifying the exact original shell. A Ctrl+C may
// abandon the eval frame entirely: verified shell return is not a verified
// exit code or proof that all process descendants have terminated.
func (s *Server) verifyTaskReturn(h *sessionHandle,p *ptyHandle,active ContextFrame,deadline time.Time) error {
	l:=transitionLease{s:s,h:h,p:p,name:h.name,deadline:deadline}
	s.mu.Lock()
	if h.managed==nil || childEnded(h.managed) || h.managed.token!=active.Token {
		s.mu.Unlock()
		return fmt.Errorf("task context changed")
	}
	s.mu.Unlock()
	if err:=l.probe(active); err!=nil { return err }
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handles[h.name]!=h || h.state!=StateRunning || h.managed==nil || childEnded(h.managed) ||
		h.managed.token!=active.Token || !managedPromptReady(h.terminalTail,active.prompt) {
		return fmt.Errorf("task context changed during verification")
	}
	return nil
}

func (c *Client) StartInteractiveTask(name,input string,timeout int,guard ShellGuard) (TaskStatus,error) {
	action:="task-start-interactive"; if timeout==0 { action+="-default" }
	return decodeTask[TaskStatus](c.send(Request{Action:action,Name:name,Input:input,TimeoutSec:timeout,ExpectHost:guard.Host,ExpectUser:guard.User,ExpectContext:guard.Context}))
}

func (c *Client) CancelTask(id string) (TaskStatus,error) {
	return decodeTask[TaskStatus](c.send(Request{Action:"task-cancel",TaskID:id}))
}

func (c *Client) InputTask(id string,sequence int64,input string) (TaskStatus,error) {
	return decodeTask[TaskStatus](c.send(Request{Action:"task-input",TaskID:id,InputSequence:sequence,Input:input}))
}
