package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ContextFrame describes a verified shell. The parent launch frame remains
// open while its child runs; its completion is required before returning.
type ContextFrame struct {
	Kind string `json:"kind"`
	Target string `json:"target,omitempty"`
	Token string `json:"token"`
	Hostname string `json:"hostname"`
	User string `json:"user"`
	UID string `json:"uid"`
	prompt string
	enterID string
	ended bool
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	IdleSeconds int `json:"idle_seconds,omitempty"`
	LastActivity time.Time `json:"last_activity,omitzero"`
}

func contextFrame(kind,target,token,prompt,id string) ContextFrame {
	f := strings.Split(token,"|")
	return ContextFrame{Kind:kind,Target:target,Token:token,Hostname:f[0],User:f[1],UID:f[2],prompt:prompt,enterID:id}
}

func newFrameID() (string,error) {
	var b [16]byte
	if _,err := rand.Read(b[:]); err != nil { return "",err }
	return hex.EncodeToString(b[:]),nil
}

// Docker's attach escape parser is independent of termios raw mode.
// Reserve a sequence outside ordinary command input for managed execs.
// Raw diagnostics must explicitly reject packets containing this sequence.
// This is per exec; never change the user's global Docker configuration.
const managedDockerDetachKeys = "ctrl-^,ctrl-^,ctrl-^,ctrl-^,ctrl-^,ctrl-^,ctrl-^,ctrl-^"
const managedDockerDetachBytes = "\x1e\x1e\x1e\x1e\x1e\x1e\x1e\x1e"

var dockerName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]*$")
var dockerID = regexp.MustCompile("^[a-f0-9]{64}$")

func validToken(token string) bool {
	f := strings.Split(token,"|")
	return len(f)==7 && validManagedToken(token,f[0],f[1])
}

// For an independently probed destination, shell PID is expected to differ.
// Namespace, boot, host and effective identity must match.
func sameEnvironment(a,b string) bool {
	if !validToken(a) || !validToken(b) { return false }
	x,y := strings.Split(a,"|"),strings.Split(b,"|")
	for _,i := range []int{0,1,2,4,5,6} { if x[i]!=y[i] { return false } }
	return true
}

func validChild(kind,parent,child,expected string) bool {
	if !validToken(parent) || !validToken(child) || parent==child { return false }
	p,c := strings.Split(parent,"|"),strings.Split(child,"|")
	switch kind {
	case "shell": return sameEnvironment(parent,child) && p[3]!=c[3]
	case "sudo":
		return c[0]==p[0] && c[1]=="root" && c[2]=="0" && p[3]!=c[3] && c[4]==p[4] && c[5]==p[5] && c[6]==p[6]
	case "docker":
		return sameEnvironment(expected,child) && (p[5]!=c[5] || p[6]!=c[6])
	}
	return false
}

type transitionLease struct {
	requireWriteGrant bool
	s *Server
	h *sessionHandle
	p *ptyHandle
	name string
	deadline time.Time
}

func (l transitionLease) checkLocked() error {
	if l.s.handles[l.name]!=l.h || l.h.state!=StateRunning || l.h.transportLost || l.h.pty!=l.p {
		return fmt.Errorf("session stopped or replaced")
	}
	if !time.Now().Before(l.deadline) { return fmt.Errorf("transition deadline exceeded") }
	return nil
}

// Observe bounded PTY suffix and frame state under a single session lock.
func (l transitionLease) snapshot(f *frameCapture) (string,ShellResult,error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	if err:=l.checkLocked(); err!=nil { return "",ShellResult{},err }
	var result ShellResult
	if f!=nil && f.done { result=f.result() }
	return l.h.terminalTail,result,nil
}

func (l transitionLease) register(id string,limit int) (*frameCapture,error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	if err:=l.checkLocked(); err!=nil { return nil,err }
	return l.h.registerFrame(id,limit),nil
}

func (l transitionLease) release(id string) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	delete(l.h.frames,id)
}

func (l transitionLease) write(wire string) error {
	if len(wire)>3500 { return fmt.Errorf("transition exceeds safe PTY line length") }
	if _,_,err := l.snapshot(nil); err != nil { return err }
	// PTY writes remain subject to the existing terminal transport limitations.
	n,err := l.p.File().WriteString(wire)
	if err==nil && n!=len(wire) { return fmt.Errorf("short transition write") }
	return err
}

func (l transitionLease) waitPrompt(prompt string) error {
	for {
		raw,_,err := l.snapshot(nil)
		if err!=nil { return err }
		if managedPromptReady(raw,prompt) { return nil }
		time.Sleep(50*time.Millisecond)
	}
}

// Run a short machine command while holding the outer transition lease.
// Wait for the exact prompt after the completion frame before another write.
func (l transitionLease) frame(input string, guard ShellGuard, prompt string) (ShellResult,error) {
	id,err := newFrameID()
	if err!=nil { return ShellResult{},err }
	if err=l.waitPrompt(prompt); err!=nil { return ShellResult{},err }
	capture,err:=l.register(id,64*1024)
	if err!=nil { return ShellResult{},err }
	defer l.release(id)
	if err=l.write(guardedShellFrame(id,input,guard)); err!=nil { return ShellResult{},err }
	for {
		raw,result,err := l.snapshot(capture)
		if err!=nil { return ShellResult{},err }
		if result.Completed && managedPromptReady(raw,prompt) {
			if result.OutputTruncated { return ShellResult{},fmt.Errorf("transition probe output truncated") }
			return result,nil
		}
		time.Sleep(50*time.Millisecond)
	}
}

func (l transitionLease) probe(f ContextFrame) error {
	r,err := l.frame(ContextProbe,ShellGuard{Context:f.Token},f.prompt)
	if err!=nil { return err }
	if r.GuardRejected || r.ExitCode!=0 || strings.TrimSpace(r.Output)!=f.Token {
		return fmt.Errorf("expected context no longer matches")
	}
	return nil
}

func (s *Server) handleTransition(req Request) Response {
	if req.TimeoutSec<1 || req.TimeoutSec>3600 { return Response{Error:"transition timeout must be 1–3600 seconds"} }
	leaving := req.Action=="context-leave"
	kind := req.Mode
	if !leaving && kind!="sudo" && kind!="docker" && kind!="shell" { return Response{Error:"unsupported context transition"} }
	if !leaving && kind=="docker" && !dockerName.MatchString(req.Command) { return Response{Error:"invalid Docker container name or ID"} }
	if req.FreshAuth && (leaving || kind!="sudo") { return Response{Error:"fresh authentication requires sudo entry"} }
	ttl,idle,limitErr:=privilegeLimits(kind,req.TTLSeconds,req.IdleSeconds)
	if !leaving && limitErr!=nil { return Response{Error:limitErr.Error()} }
	s.mu.Lock()
	h:=s.handles[req.Name]
	if h==nil || h.state!=StateRunning || h.transportLost || h.pty==nil || h.managed==nil || h.managed.token=="" || h.agentBusy || h.agentPoisoned {
		s.mu.Unlock()
		return Response{Error:"transition requires an idle, bound, healthy guarded session"}
	}
	m:=h.managed
	if !leaving && (kind=="sudo" || kind=="docker") && m.profile!=nil {
		if req.TTLSeconds==0 { req.TTLSeconds=m.profile.PrivilegeTTLSeconds }
		if req.IdleSeconds==0 { req.IdleSeconds=m.profile.PrivilegeIdleSeconds }
		ttl,idle,limitErr=privilegeLimits(kind,req.TTLSeconds,req.IdleSeconds)
		if limitErr!=nil { s.mu.Unlock(); return Response{Error:limitErr.Error()} }
	}
	s.refreshManagedLocked(h,time.Now())
	if h.agentPoisoned || (!leaving && m.expiryReason!="") { s.mu.Unlock(); return Response{Error:"context lost or privilege expired; inspect and explicitly leave or recover"} }
	if len(m.stack)==0 { s.mu.Unlock(); return Response{Error:"missing managed context stack; recreate session"} }
	if leaving && len(m.stack)<2 { s.mu.Unlock(); return Response{Error:"already at initial context; use stop or kill to close session"} }
	current:=m.stack[len(m.stack)-1]
	if req.ExpectContext!="" && req.ExpectContext!=current.Token {
		s.mu.Unlock(); return Response{Error:"transition source token does not match"}
	}
	if !leaving && kind=="sudo" && current.UID=="0" {
		s.mu.Unlock(); return Response{Error:"already root in current context"}
	}
	if !leaving {
		p:=s.operationPolicy(); reason:=""
		if (kind=="sudo" && p.DenySudo) || (kind=="docker" && p.DenyDocker) { reason="transition_denied" } else if len(m.stack)>p.MaxContextDepth { reason="context_depth" } else if req.TimeoutSec>p.MaxExecSeconds { reason="transition_deadline_exceeds_ceiling" } else if kind!="shell" && (ttl>time.Duration(p.MaxPrivilegeTTLSeconds)*time.Second || idle>time.Duration(p.MaxPrivilegeIdleSeconds)*time.Second) { reason="privilege_duration_exceeds_ceiling" } else if !s.activeOperationCapacityLocked() { reason="operation_capacity" }
		if reason!="" { resp:=s.denyPolicyLocked(h,reason); s.mu.Unlock(); return resp }
		if !s.admitAuditLocked(h,"context_enter") { s.mu.Unlock(); return Response{Error:"required admission audit unavailable"} }
	}
	h.agentBusy=true
	if !leaving { touchContexts(m,time.Now()) }
	if leaving { s.auditLocked(h,"context_transition","requested_leave") } else { s.auditLocked(h,"context_transition","requested_"+kind) }
	m.transition="transitioning"
	if kind=="sudo" { m.transition="authentication_pending" }
	l:=transitionLease{s:s,h:h,p:h.pty,name:req.Name,deadline:time.Now().Add(time.Duration(req.TimeoutSec)*time.Second)}
	var parent ContextFrame
	if leaving { parent=m.stack[len(m.stack)-2] }
	s.mu.Unlock()
	safe:=false
	defer func(){
		s.mu.Lock()
		defer s.mu.Unlock()
		if safe { touchContexts(m,time.Now()) }
		h.agentBusy=false
		m.transition=""
		if !safe { h.agentPoisoned=true; m.uncertainReason="transition_uncertain" }
		s.refreshManagedLocked(h,time.Now())
		if !safe { s.auditLocked(h,"context_transition","uncertain") }
	}()
	fail:=func(err error) Response { return Response{Error:fmt.Sprintf("transition uncertain; recreate session: %v",err)} }
	if err:=l.probe(current); err!=nil { return fail(err) }
	if leaving {
		id,err:=newFrameID()
		if err!=nil { return fail(err) }
		capture,err:=l.register(id,0)
		if err!=nil { return fail(err) }
		defer l.release(id)
		if err=l.write(guardedShellFrame(id,"exit",ShellGuard{Context:current.Token})); err!=nil { return fail(err) }
		for {
			raw,r,err:=l.snapshot(capture)
			if err!=nil { return fail(err) }
			if r.Completed && r.GuardRejected { return fail(fmt.Errorf("leave guard rejected")) }
			s.mu.Lock()
			ended:=childEnded(m)
			s.mu.Unlock()
			if ended && managedPromptReady(raw,parent.prompt) { break }
			time.Sleep(50*time.Millisecond)
		}
		if err:=l.probe(parent); err!=nil { return fail(err) }
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.handles[req.Name]!=h || h.state!=StateRunning || h.transportLost { return fail(fmt.Errorf("session stopped")) }
		m.stack=m.stack[:len(m.stack)-1]
		m.token,m.prompt=parent.Token,parent.prompt
		m.generation++
		s.refreshManagedLocked(h,time.Now())
		s.auditLocked(h,"context_leave","verified_parent")
		safe=true
		status:=managedStatus(h); if m.expiryReason!="" { status.State="expired" } else { status.State="ready" }
		return Response{Success:true,Data:status}
	}

	id,err:=newFrameID()
	if err!=nil { return fail(err) }
	prompt:="shelli-ready-"+id+":"
	launch:="command env PS1="+prompt+" bash --noprofile --norc -i"
	expected:=""
	target:=req.Command
	if kind=="sudo" {
		launch="command sudo -- env PS1="+prompt+" bash --noprofile --norc -i"
		if req.FreshAuth { launch="command sudo -k -- env PS1="+prompt+" bash --noprofile --norc -i" }
	} else if kind=="docker" {
		// Resolve the requested container to its immutable ID. Independently
		// probe its default exec identity before opening the interactive shell.
		r,err:=l.frame("command docker inspect --type container --format '{{.Id}}' -- "+bashQuote(target),ShellGuard{Context:current.Token},current.prompt)
		if err!=nil { return fail(err) }
		resolved:=strings.TrimSpace(r.Output)
		if r.GuardRejected { return fail(fmt.Errorf("Docker inspection guard rejected")) }
		if r.ExitCode!=0 || !dockerID.MatchString(resolved) {
			safe=true
			return Response{Error:"Docker container inspection failed; parent retained"}
		}
		r,err=l.frame("command docker exec "+resolved+" bash --noprofile --norc -c "+bashQuote(ContextProbe),ShellGuard{Context:current.Token},current.prompt)
		if err!=nil { return fail(err) }
		if r.GuardRejected { return fail(fmt.Errorf("Docker identity probe guard rejected")) }
		expected=strings.TrimSpace(r.Output)
		if r.ExitCode!=0 || !validToken(expected) {
			safe=true
			return Response{Error:"Docker destination identity probe failed; parent retained"}
		}
		target=resolved
		launch="command docker exec -it --detach-keys="+managedDockerDetachKeys+" "+resolved+" env PS1="+prompt+" bash --noprofile --norc -i"
	}
	capture,err:=l.register(id,0)
	if err!=nil { return fail(err) }
	defer l.release(id)
	if err=l.write(guardedShellFrame(id,launch,ShellGuard{Context:current.Token})); err!=nil { return fail(err) }
	for {
		raw,r,err:=l.snapshot(capture)
		if err!=nil { return fail(err) }
		if r.Completed {
			if r.GuardRejected { return fail(fmt.Errorf("entry guard rejected")) }
			// Sudo denied, launcher failed or child exited before binding.
			// Do not report a successful entry; verify parent before reuse.
			if err:=l.probe(current); err!=nil { return fail(err) }
			safe=true
			s.mu.Lock(); s.auditLocked(h,"context_enter","failed_parent_verified"); s.mu.Unlock()
			return Response{Error:fmt.Sprintf("entry ended before child binding (status %d); verified parent retained",r.ExitCode)}
		}
		if managedPromptReady(raw,prompt) { break }
		time.Sleep(50*time.Millisecond)
	}
	r,err:=l.frame(ContextProbe,ShellGuard{},prompt)
	if err!=nil { return fail(err) }
	token:=strings.TrimSpace(r.Output)
	if r.ExitCode!=0 || !validChild(kind,current.Token,token,expected) {
		return fail(fmt.Errorf("child identity verification failed"))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err:=l.checkLocked(); err!=nil { return fail(err) }
	if capture.done || !managedPromptReady(h.terminalTail,prompt) { return fail(fmt.Errorf("child exited or prompt changed during verification")) }
	f:=contextFrame(kind,target,token,prompt,id)
	now:=time.Now()
	if ttl>0 { f.ExpiresAt=now.Add(ttl); f.IdleSeconds=int(idle/time.Second); f.LastActivity=now }
	m.stack=append(m.stack,f)
	m.token,m.prompt=token,prompt
	m.generation++
	s.refreshManagedLocked(h,time.Now())
	s.auditLocked(h,"context_enter","verified_"+kind)
	safe=true
	status:=managedStatus(h); if m.expiryReason!="" { status.State="expired" } else { status.State="ready" }
	return Response{Success:true,Data:status}
}

func (c *Client) EnterContext(name,kind,target string,fresh bool,timeout int) (*ManagedStatus,error) {
	if timeout<1 || timeout>3600 { return nil,fmt.Errorf("invalid transition timeout") }
	return c.EnterContextLimited(name,kind,target,fresh,timeout,0,0)
}

func (c *Client) EnterContextLimited(name,kind,target string,fresh bool,timeout,ttl,idle int) (*ManagedStatus,error) {
	if timeout<1 || timeout>3600 { return nil,fmt.Errorf("invalid transition timeout") }
	resp,err:=c.send(Request{Action:"context-enter",Name:name,Mode:kind,Command:target,FreshAuth:fresh,TimeoutSec:timeout,TTLSeconds:ttl,IdleSeconds:idle})
	if err!=nil { return nil,err }
	return decodeManagedStatus(resp)
}

func (c *Client) LeaveContext(name string,timeout int) (*ManagedStatus,error) {
	if timeout<1 || timeout>3600 { return nil,fmt.Errorf("invalid transition timeout") }
	resp,err:=c.send(Request{Action:"context-leave",Name:name,TimeoutSec:timeout})
	if err!=nil { return nil,err }
	return decodeManagedStatus(resp)
}
