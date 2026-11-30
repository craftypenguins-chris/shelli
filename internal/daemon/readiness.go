package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const defaultReadyTimeout = 120
const maxReadyTimeout = 900

// Authentication classification is advisory. Only the exact nonce prompt
// and a same-frame identity probe authorize operations. Never return the
// actual prompt text (which may contain sensitive information).
func startupHint(tail string) string {
	tail=strings.ToLower(tail)
	for _,s:=range []string{"permission denied","authentication failed","access denied","certificate has expired","certificate expired","not logged in","login expired","credentials expired","host key verification failed","connection refused","connection reset","connection timed out","no route to host","could not resolve hostname"} {
		if strings.Contains(tail,s) { return "connection_or_authentication_error" }
	}
	for _,s:=range []string{"enter password","password:","password for ","passphrase for ","verification code","one-time password","otp:","duo push","approve the","mfa challenge","touch your security key","tap your security key","authenticator"} {
		if strings.Contains(tail,s) { return "authentication_prompt_observed" }
	}
	return ""
}

// Called under Server.mu, only before the initial bind. A timeout is
// latched; a late prompt cannot silently reopen the session.
func (s *Server) refreshReadinessLocked(h *sessionHandle,now time.Time) {
	m:=h.managed
	if m==nil || m.token!="" || h.state!=StateRunning || h.agentBusy || h.agentPoisoned { return }
	if managedPromptReady(h.terminalTail,m.prompt) { m.readyDeadline=time.Time{}; return }
	if !m.readyDeadline.IsZero() && !now.Before(m.readyDeadline) {
		h.agentPoisoned=true
		m.uncertainReason="startup_readiness_timeout"
		s.auditLocked(h,"session_readiness","timeout")
	}
}

func readinessState(h *sessionHandle) (string,string) {
	m:=h.managed
	if h.transportLost || h.state!=StateRunning { return "closed","" }
	if h.agentPoisoned {
		if m.uncertainReason=="startup_readiness_timeout" { return "timed_out","" }
		return "uncertain",""
	}
	if m.transition!="" { return m.transition,"" }
	if h.agentBusy { return "executing","" }
	if m.expiryReason!="" { return "expired","" }
	if m.token!="" {
		if managedPromptReady(h.terminalTail,m.prompt) { return "verified","" }
		return "prompt_pending",""
	}
	if managedPromptReady(h.terminalTail,m.prompt) { return "prompt_ready","" }
	hint:=startupHint(h.terminalTail)
	if hint=="authentication_prompt_observed" { return "authentication_pending",hint }
	if hint!="" { return "connection_pending",hint }
	return "starting",""
}

// WaitReady is an observer until a single explicitly requested bind. The
// instance is pinned before waiting and checked again atomically by the
// daemon when binding. Never retry an ambiguous bind or auto-reconnect.
func (c *Client) WaitReady(ctx context.Context,name string,timeout int,bind bool) (*ManagedStatus,error) {
	if timeout<1 || timeout>maxReadyTimeout { return nil,fmt.Errorf("readiness wait must be 1–900 seconds") }
	deadline:=time.Now().Add(time.Duration(timeout)*time.Second)
	instance:=""
	var last *ManagedStatus
	for {
		if err:=ctx.Err(); err!=nil { return last,err }
		st,err:=c.ManagedContext(name)
		if err!=nil { return last,err }
		if st==nil || st.Readiness=="" { return nil,fmt.Errorf("readiness requires a guarded session and updated daemon") }
		if instance=="" { instance=st.InstanceID }
		if instance=="" || st.InstanceID!=instance { return last,fmt.Errorf("session instance changed during readiness wait") }
		last=st
		switch st.State {
		case "stopped","uncertain","expired":
			return st,fmt.Errorf("session is %s (readiness %s, stop reason %s, uncertainty %s)",st.State,st.Readiness,st.StopReason,st.UncertainReason)
		}
		if bind && st.Token!="" { return st,fmt.Errorf("wait-and-bind requires an unbound session") }
		if st.Readiness=="prompt_ready" && st.State=="unbound" {
			if !bind { return st,nil }
			if err:=ctx.Err(); err!=nil { return st,err }
			remaining:=int(time.Until(deadline).Seconds())
			if remaining<1 { return st,fmt.Errorf("readiness deadline exceeded before bind; no bind sent") }
			resp,err:=c.send(Request{Action:"context-bind-instance",Name:name,ExpectedInstance:instance,TimeoutSec:remaining})
			if err!=nil { return st,err }
			return decodeManagedStatus(resp)
		}
		if st.Readiness=="verified" && st.State=="ready" { return st,nil }
		if !time.Now().Before(deadline) { return st,fmt.Errorf("readiness wait expired (%s); inspect context --json and authenticate externally if needed",st.Readiness) }
		select {
		case <-ctx.Done(): return st,ctx.Err()
		case <-time.After(100*time.Millisecond):
		}
	}
}
