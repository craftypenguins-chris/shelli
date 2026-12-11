package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ShellResult distinguishes remote completion from transport failures.
type ShellResult struct {
	Output string `json:"output"`
	ExitCode int `json:"exit_code"`
	Completed bool `json:"completed"`
	GuardRejected bool `json:"guard_rejected,omitempty"`
	OutputTruncated bool `json:"output_truncated,omitempty"`
	DroppedBytes int64 `json:"dropped_bytes,omitempty"`
}

// bashQuote encodes input on a single physical terminal line.
func bashQuote(input string) string {
	var b strings.Builder
	b.WriteString("$'")
	for i := 0; i < len(input); i++ {
		c := input[i]
		if c < 32 || c >= 127 {
			fmt.Fprintf(&b, "\\%03o", c)
		} else {
			if c == '\\' || c == '\'' {
				b.WriteByte('\\')
			}
			b.WriteByte(c)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

// ContextProbe runs without changing the calling shell. $$ identifies the
// interactive Bash process even inside command substitution.
const ContextProbe = "( h=$(command hostname) && u=$(command id -un) && b=$(command cat /proc/sys/kernel/random/boot_id) && p=$(command readlink /proc/self/ns/pid) && m=$(command readlink /proc/self/ns/mnt) && [[ -n $h && -n $u && -n $b && -n $p && -n $m ]] && builtin printf '%s|%s|%s|%s|%s|%s|%s' \"$h\" \"$u\" \"$EUID\" \"$$\" \"$b\" \"$p\" \"$m\" )"

type ShellGuard struct {
	Host string
	User string
	Context string
}

func (g ShellGuard) enabled() bool {
	return g.Host != "" || g.User != "" || g.Context != ""
}

func shellFrame(id, input string) string {
	return guardedShellFrame(id, input, ShellGuard{})
}

func guardedShellFrame(id, input string, g ShellGuard) string {
	begin := fmt.Sprintf("builtin printf '\\036%s:B\\037'; ", id)
	finish := fmt.Sprintf("if builtin eval %s; then builtin printf '\\036%s:E:0\\037'; else builtin printf '\\036%s:E:%%s\\037' \"$?\"; fi", bashQuote(input), id, id)
	if !g.enabled() {
		return begin + finish + "\n"
	}
	var checks []string
	if g.Host != "" {
		checks = append(checks, "actual=$(command hostname) && builtin test \"$actual\" = "+bashQuote(g.Host))
	}
	if g.User != "" {
		checks = append(checks, "actual=$(command id -un) && builtin test \"$actual\" = "+bashQuote(g.User))
	}
	if g.Context != "" {
		checks = append(checks, "actual=$( "+ContextProbe+" ) && builtin test \"$actual\" = "+bashQuote(g.Context))
	}
	return begin + "if ( " + strings.Join(checks, " && ") + " ); then " + finish +
		fmt.Sprintf("; else builtin printf '\\036%s:R:125\\037'; fi\n", id)
}

func parseShellFrame(raw, id string) (ShellResult, bool) {
	start := "\x1e" + id + ":B\x1f"
	i := strings.Index(raw, start)
	if i < 0 {
		return ShellResult{}, false
	}
	out := raw[i+len(start):]
	re := regexp.MustCompile("\x1e" + regexp.QuoteMeta(id) + ":([ER]):([0-9]{1,3})\x1f")
	m := re.FindStringSubmatchIndex(out)
	if m == nil {
		return ShellResult{Output: out}, false
	}
	code, err := strconv.Atoi(out[m[4]:m[5]])
	if err != nil || code > 255 {
		return ShellResult{Output: out[:m[0]]}, false
	}
	return ShellResult{Output: out[:m[0]], ExitCode: code, Completed: true, GuardRejected: out[m[2]:m[3]] == "R"}, true
}

// handleShellExec serializes framed commands on an idle Bash PTY.
// An ambiguous failure poisons framed execution until the session is recreated.
func (s *Server) handleShellExec(req Request) Response {
	useDefault:=strings.HasSuffix(req.Action,"-default")
	if useDefault { req.Action=strings.TrimSuffix(req.Action,"-default"); if req.TimeoutSec!=0 { return Response{Error:"default execution requires omitted timeout"} } }
	interactive:=req.Action=="task-start-interactive"
	detached:=req.Action=="task-start" || interactive
	limit:=3600
	if detached { limit=86400 }
	if !useDefault && (req.TimeoutSec < 1 || req.TimeoutSec > limit) {
		return Response{Error: fmt.Sprintf("shell timeout must be between 1 and %d seconds",limit)}
	}
	if strings.ContainsRune(req.Input, 0) {
		return Response{Error: "NUL is not supported in shell input"}
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return Response{Error: err.Error()}
	}
	id := hex.EncodeToString(nonce[:])
	guard := ShellGuard{Host: req.ExpectHost, User: req.ExpectUser, Context: req.ExpectContext}
	if strings.ContainsRune(guard.Host+guard.User+guard.Context, 0) {
		return Response{Error: "NUL is not supported in context expectations"}
	}
	if req.Action == "shell-exec-guarded" && !guard.enabled() {
		return Response{Error: "guarded execution requires an expectation"}
	}
	s.mu.Lock()
	h := s.handles[req.Name]
	if s.stopping { s.mu.Unlock(); return Response{Error:"daemon is shutting down"} }
	if h == nil || h.state != StateRunning || h.transportLost || h.pty == nil || h.screen != nil {
		s.mu.Unlock()
		return Response{Error: "shell execution requires a running non-TUI Bash session"}
	}
	if useDefault {
		req.TimeoutSec=300
		if h.managed!=nil && h.managed.profile!=nil { req.TimeoutSec=h.managed.profile.ExecutionTimeout }
		if req.TimeoutSec<1 || req.TimeoutSec>limit { s.mu.Unlock(); return Response{Error:"invalid stored execution timeout"} }
	}
	if detached && (h.managed==nil || len(h.managed.stack)==0) { s.mu.Unlock(); return Response{Error:"detached tasks require a bound guarded session"} }
	s.refreshManagedLocked(h,time.Now())
	if !h.agentBusy && h.agentPoisoned && h.managed!=nil && h.managed.uncertainReason=="child_exited" {
		s.auditLocked(h,"exec","denied_child_exited")
		s.mu.Unlock()
		if detached { return Response{Error:"child context exited; task not accepted"} }
		return Response{Success:true,Data:ShellResult{Completed:true,GuardRejected:true,ExitCode:125}}
	}
	if h.agentBusy || h.agentPoisoned {
		s.mu.Unlock()
		return Response{Error: "session busy or completion uncertain; recreate uncertain sessions"}
	}
	if h.managed!=nil && h.managed.expiryReason!="" {
		s.auditLocked(h,"exec","denied_privilege_expired")
		s.mu.Unlock()
		return Response{Error:"privileged context expired; explicitly leave or close session; command not sent"}
	}
	binding := req.Action == "context-bind" || req.Action == "context-bind-instance"
	policy:=s.operationPolicy()
	reason:=""
	if h.managed==nil && policy.RequireGuarded { reason="guarded_session_required" } else if interactive && policy.DenyInteractive { reason="interactive_denied" } else if !binding && ((!detached && req.TimeoutSec>policy.MaxExecSeconds) || (detached && req.TimeoutSec>policy.MaxTaskSeconds)) { reason="execution_deadline_exceeds_ceiling" } else if !s.activeOperationCapacityLocked() { reason="operation_capacity" }
	if reason!="" { resp:=s.denyPolicyLocked(h,reason); s.mu.Unlock(); return resp }
	if req.Action=="context-bind-instance" && (h.managed==nil || req.ExpectedInstance=="" || req.ExpectedInstance!=h.managed.instance) { s.mu.Unlock(); return Response{Error:"session instance changed before bind"} }
	if binding {
		if h.managed == nil || h.managed.token != "" {
			s.mu.Unlock()
			return Response{Error: "binding requires an unbound guarded session"}
		}
		if !managedPromptReady(h.terminalTail, h.managed.prompt) {
			s.mu.Unlock()
			return Response{Error: "guarded Bash not ready; inspect session output and complete authentication before binding"}
		}
		guard = ShellGuard{Host: h.managed.expectedHost, User: h.managed.expectedUser}
		req.Input = ContextProbe
	} else if h.managed != nil {
		if h.managed.token == "" {
			s.mu.Unlock()
			return Response{Error: "guarded session is unbound; run context --bind after authentication"}
		}
		current := strings.Split(h.managed.token, "|")
		if len(current) != 7 { s.mu.Unlock(); return Response{Error:"invalid managed token; recreate session"} }
		if (guard.Host != "" && guard.Host != current[0]) || (guard.User != "" && guard.User != current[1]) || (guard.Context != "" && guard.Context != h.managed.token) {
			s.mu.Unlock()
			if detached { return Response{Error:"task context expectation mismatch; task not accepted"} }
			return Response{Success:true, Data:ShellResult{ExitCode:125, Completed:true, GuardRejected:true}}
		}
		guard.Context = h.managed.token
	}
	wire := guardedShellFrame(id, req.Input, guard)
	if detached { wire=taskShellFrame(id,req.Input,guard,interactive) }
	if len(wire) > 3500 {
		s.mu.Unlock()
		return Response{Error: "command exceeds safe PTY line length; use a script"}
	}
	var active ContextFrame
	if h.managed != nil && !binding && len(h.managed.stack)>0 { active=h.managed.stack[len(h.managed.stack)-1] }
	if !s.admitAuditLocked(h,"framed_execution") { s.mu.Unlock(); return Response{Error:"required admission audit unavailable"} }
	h.agentBusy = true
	capture:=h.registerFrame(id,maxFrameOutput)
	p := h.pty
	var task *taskRecord
	var accepted TaskStatus
	if detached {
		var err error
		task,err=s.reserveTaskLocked(h,id,capture,req.TimeoutSec,interactive)
		if err!=nil { delete(h.frames,id); h.agentBusy=false; s.mu.Unlock(); return Response{Error:err.Error()} }
		accepted=task.snapshot()
	}
	s.mu.Unlock()
	run:=func() (response Response) {
	completed := false
	admitted:=false
	defer func() {
		if recovered:=recover(); recovered!=nil { completed=false; response=Response{Error:"execution worker panic; outcome uncertain"} }
		s.mu.Lock()
		delete(h.frames,id)
		h.agentBusy = false
		if !completed {
			h.agentPoisoned = true
			if h.managed!=nil && h.managed.uncertainReason=="" { h.managed.uncertainReason="command_uncertain"; s.auditLocked(h,"exec","uncertain") }
		}
		s.refreshManagedLocked(h,time.Now())
		if task!=nil { s.finishTaskLocked(h,task,response,admitted) }
		s.mu.Unlock()
	}()

	// Do not inject commands into an unexpected prompt. In managed mode
	// the previous command may have completed just before Bash redraws PS1.
	if active.Token != "" {
		readyDeadline:=time.Now().Add(2*time.Second)
		for {
			s.mu.Lock()
			if s.handles[req.Name]!=h || h.state!=StateRunning || h.transportLost {
				s.mu.Unlock()
				return Response{Error:"session stopped before command was sent"}
			}
			if active.enterID!="" {
				if childEnded(h.managed) {
					h.agentPoisoned=true
					h.managed.uncertainReason="child_exited"
					completed=true
					s.mu.Unlock()
					return Response{Success:true,Data:ShellResult{Completed:true,GuardRejected:true,ExitCode:125}}
				}
			}
			ready:=managedPromptReady(h.terminalTail,active.prompt)
			s.mu.Unlock()
			if ready { break }
			if !time.Now().Before(readyDeadline) { return Response{Error:"expected managed Bash prompt not observed; command not sent; recreate session"} }
			time.Sleep(50*time.Millisecond)
		}
	}
	s.mu.Lock()
	if s.stopping || s.handles[req.Name]!=h || h.state!=StateRunning || h.transportLost { s.mu.Unlock(); return Response{Error:"session stopped before command was sent"} }
	if h.managed!=nil {
		// Recheck before admitting work, including idle deadline even while reserved.
		if reason:=expiredContext(h.managed,time.Now(),false); reason!="" { h.managed.expiryReason=reason }
		s.refreshManagedLocked(h,time.Now())
		if h.managed.expiryReason!="" { completed=true; s.auditLocked(h,"exec","denied_privilege_expired"); s.mu.Unlock(); return Response{Error:"privileged context expired; command not sent"} }
		touchContexts(h.managed,time.Now())
	}
	if task!=nil {
		now:=time.Now(); task.status.StartedAt=&now; task.status.State="running"
	}
	admitted=true
	s.mu.Unlock()
	if n, err := p.File().WriteString(wire); err != nil || n!=len(wire) {
		if err!=nil { return Response{Error:err.Error()} }; return Response{Error:"short command write; outcome uncertain"}
	}
	deadline := time.Now().Add(time.Duration(req.TimeoutSec)*time.Second)
	var result ShellResult
	for {
		s.mu.Lock()
		same := s.handles[req.Name] == h
		running := h.state == StateRunning && !h.transportLost
		completed = capture.done
		now:=time.Now()
		verifyReturn,interrupted,controlFailed,contextLost:=false,false,false,false
		verifyDeadline:=now.Add(taskCancelGrace)
		if task!=nil {
			controlFailed=task.controlFailed
			contextLost=h.managed==nil || childEnded(h.managed) || h.managed.token!=active.Token
			if deadline.Before(verifyDeadline) { verifyDeadline=deadline }
			if task.status.CancelRequested && task.cancelDeadline.Before(verifyDeadline) { verifyDeadline=task.cancelDeadline }
			if task.status.CancelRequested && !capture.done && capture.admitted && managedPromptReady(h.terminalTail,active.prompt) { interrupted=true }
			if task.status.CancelRequested && task.cancelDeadline.Before(deadline) { deadline=task.cancelDeadline }
			if completed || interrupted || controlFailed || contextLost || !same || !running || !now.Before(deadline) {
				task.controlClosed=true
				verifyReturn=(completed || interrupted) && (task.status.CancelRequested || task.inputSent) && !capture.rejected
				// A missing completion frame must not capture our verification probe.
				if interrupted { delete(h.frames,id) }
			}
		}
		if completed || interrupted || controlFailed || contextLost || !same || !running || !now.Before(deadline) {
			result = capture.result()
		}
		s.mu.Unlock()
		if !same {
			completed=false
			return Response{Error: "session replaced; remote outcome uncertain", Data: result}
		}
		if controlFailed || contextLost {
			completed=false
			return Response{Error:"task control or context uncertain; session quarantined",Data:result}
		}
		if verifyReturn {
			if !running || s.verifyTaskReturn(h,p,active,verifyDeadline)!=nil {
				completed=false
				return Response{Error:"task return could not be verified; session quarantined",Data:result}
			}
			s.mu.Lock()
			task.status.ContextVerified=true
			s.auditLocked(h,"task_control","verified_context_return")
			s.mu.Unlock()
			if interrupted { completed=true; return Response{Success:true,Data:result} }
		}
		if completed {
			s.mu.Lock()
			if s.handles[req.Name] != h || h.state != StateRunning || h.transportLost {
				completed=false
				s.mu.Unlock()
				return Response{Error: "session stopped or replaced; outcome uncertain", Data:result}
			}
			if h.managed != nil && result.GuardRejected { h.agentPoisoned = true; h.managed.uncertainReason="guard_rejected"; s.auditLocked(h,"exec","guard_rejected") }
			if binding {
				token := strings.TrimSpace(result.Output)
				if result.GuardRejected || result.OutputTruncated || result.ExitCode != 0 || !validManagedToken(token, h.managed.expectedHost, h.managed.expectedUser) {
					h.agentPoisoned = true
					s.mu.Unlock()
					return Response{Error: "initial identity verification failed; recreate guarded session"}
				}
				h.managed.token = token
				h.managed.generation = 1
				h.managed.stack = []ContextFrame{contextFrame("initial","",token,h.managed.prompt,"")}
				s.auditLocked(h,"context_bind","verified")
				status := managedStatus(h)
				status.State = "ready"
				status.Readiness="prompt_pending"
				if managedPromptReady(h.terminalTail,h.managed.prompt) { status.Readiness="verified" }
				s.mu.Unlock()
				return Response{Success:true, Data:status}
			}
			if h.managed!=nil && !result.GuardRejected { touchContexts(h.managed,time.Now()); s.auditLocked(h,"exec",fmt.Sprintf("exit_%d",result.ExitCode)) }
			s.mu.Unlock()
			return Response{Success: true, Data: result}
		}
		if !running || !time.Now().Before(deadline) {
			return Response{Error: "remote completion not observed; outcome uncertain; recreate session before further framed commands", Data: result}
		}
		time.Sleep(50*time.Millisecond)
	}
	}
	if detached { go run(); return Response{Success:true,Data:accepted} }
	return run()
}

func (c *Client) ShellExec(name, input string, timeout int) (*ShellResult, error) {
	return c.ShellExecGuarded(name, input, timeout, ShellGuard{})
}

func (c *Client) ShellExecGuarded(name, input string, timeout int, guard ShellGuard) (*ShellResult, error) {
	if timeout < 0 || timeout > 3600 {
		return nil, fmt.Errorf("shell timeout must be between 1 and 3600 seconds")
	}
	action := "shell-exec"
	if guard.enabled() {
		action = "shell-exec-guarded"
	}
	if timeout==0 { action+="-default" }
	resp, err := c.send(Request{Action: action, Name: name, Input: input, TimeoutSec: timeout,
		ExpectHost: guard.Host, ExpectUser: guard.User, ExpectContext: guard.Context})
	if err != nil {
		return nil, err
	}
	var result ShellResult
	if resp.Data != nil {
		if err := decodeShellResult(resp.Data, &result); err != nil {
			return nil, err
		}
	}
	if !resp.Success {
		return &result, fmt.Errorf("%s", resp.Error)
	}
	if !result.Completed {
		return &result, fmt.Errorf("missing remote completion")
	}
	return &result, nil
}

func decodeShellResult(data interface{}, result *ShellResult) error {
	b, err := json.Marshal(data)
	if err != nil { return err }
	return json.Unmarshal(b, result)
}
