package daemon

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const defaultPrivilegeTTL = 30*time.Minute
const defaultPrivilegeIdle = 10*time.Minute

// Limits apply to sudo and Docker entry, including non-root Docker identities.
// An ancestor's deadline cannot be extended by entering another shell.
func privilegeLimits(kind string, ttlSec,idleSec int) (time.Duration,time.Duration,error) {
	if ttlSec<0 || idleSec<0 || ttlSec>86400 || idleSec>86400 { return 0,0,fmt.Errorf("privilege limits must be between 1 second and 24 hours") }
	if kind=="shell" {
		if ttlSec!=0 || idleSec!=0 { return 0,0,fmt.Errorf("privilege limits apply to sudo or Docker entry") }
		return 0,0,nil
	}
	ttl,idle:=defaultPrivilegeTTL,defaultPrivilegeIdle
	if ttlSec>0 { ttl=time.Duration(ttlSec)*time.Second }
	if idleSec>0 { idle=time.Duration(idleSec)*time.Second }
	return ttl,idle,nil
}

func expiredContext(m *managedContext, now time.Time, busy bool) string {
	for _,f:=range m.stack {
		if !f.ExpiresAt.IsZero() && !now.Before(f.ExpiresAt) { return "privilege_lifetime_expired" }
		if !busy && f.IdleSeconds>0 && !f.LastActivity.IsZero() && !now.Before(f.LastActivity.Add(time.Duration(f.IdleSeconds)*time.Second)) { return "privilege_idle_expired" }
	}
	return ""
}

func touchContexts(m *managedContext,now time.Time) {
	// Never renew an expired authorization by activity.
	if m.expiryReason!="" || expiredContext(m,now,true)!="" { return }
	for i:=range m.stack {
		if m.stack[i].IdleSeconds>0 { m.stack[i].LastActivity=now }
	}
}

func childEnded(m *managedContext) bool {
	return len(m.stack)>1 && m.stack[len(m.stack)-1].ended
}

// Called with Server.mu, for new PTY bytes only. Keep a tiny carry across
// reads so split completion markers are detected without scanning history.
func (s *Server) observeManagedOutput(h *sessionHandle,data []byte) {
	m:=h.managed
	if m==nil { return }
	raw:=m.markerTail+string(data)
	for i:=1;i<len(m.stack);i++ {
		f:=&m.stack[i]
		if f.ended || f.enterID=="" { continue }
		for _,typ:=range []string{"E:","R:"} {
			prefix:="\x1e"+f.enterID+":"+typ
			if at:=strings.Index(raw,prefix); at>=0 {
				end:=strings.IndexByte(raw[at+len(prefix):],0x1f)
				if end>=1 && end<=3 { f.ended=true }
			}
		}
	}
	if len(raw)>128 { raw=raw[len(raw)-128:] }
	m.markerTail=raw
	if !h.agentBusy { s.refreshManagedLocked(h,time.Now()) }
}

// Called with Server.mu. Expiration is a denial of new operations, not a
// promise to interrupt an existing remote process or silently switch shells.
func (s *Server) refreshManagedLocked(h *sessionHandle,now time.Time) {
	m:=h.managed
	if m==nil || h.state!=StateRunning { return }
	s.refreshReadinessLocked(h,now)
	if !h.agentBusy && !h.agentPoisoned && childEnded(m) {
		h.agentPoisoned=true
		m.uncertainReason="child_exited"
		s.auditLocked(h,"context_lost","child_exited")
	}
	reason:=expiredContext(m,now,h.agentBusy)
	// A previously expired idle deadline remains latched during a leave.
	if reason=="" && m.expiryReason!="" { reason=expiredContext(m,now,false) }
	if reason!="" && m.expiryReason=="" { s.auditLocked(h,"privilege_expired",reason) }
	m.expiryReason=reason
	s.refreshFilesystemGrantLocked(h,now)
}

func (s *Server) monitorManaged() {
	t:=time.NewTicker(250*time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.cleanupStopChan: return
		case now:=<-t.C:
			s.mu.Lock()
			for _,h:=range s.handles { s.refreshManagedLocked(h,now); s.cleanupAbandonedStartupLocked(h,now) }
			s.pruneTasksLocked(now,maxTaskRecords)
			s.mu.Unlock()
		}
	}
}

// Audit records deliberately omit commands, tokens, output and authentication
// material. This local log is not tamper-proof against the owner UID.
type securityEvent struct {
	Time time.Time `json:"time"`
	Event string `json:"event"`
	Result string `json:"result"`
	LocalUID int `json:"local_uid"`
	Session string `json:"session,omitempty"`
	Instance string `json:"instance_id,omitempty"`
	Generation int `json:"generation,omitempty"`
	Host string `json:"hostname,omitempty"`
	User string `json:"user,omitempty"`
	Depth int `json:"depth"`
	TaskID string `json:"task_id,omitempty"`
}

func (s *Server) auditLocked(h *sessionHandle,event,result string) {
	_ = s.writeAuditLocked(h,event,result,false)
}

// Strict audit is an admission gate only. Leave, recover, cancellation,
// stop and shutdown remain available even if the audit destination fails.
func (s *Server) admitAuditLocked(h *sessionHandle,event string) bool {
	required:=s.configuration!=nil && s.configuration.Settings.AuditRequired
	if required && s.auditFailed { return false }
	err:=s.writeAuditLocked(h,event,"admitted",required)
	return err==nil || !required
}

func (s *Server) writeAuditLocked(h *sessionHandle,event,result string,durable bool) error {
	if s.auditFile==nil {
		if durable { s.auditFailed=true; return fmt.Errorf("audit unavailable") }
		return nil
	}
	e:=securityEvent{Time:time.Now().UTC(),Event:event,Result:result,LocalUID:os.Geteuid()}
	if h!=nil {
		e.Session=h.name
		e.TaskID=h.activeTask
		if m:=h.managed; m!=nil {
			e.Instance=m.instance; e.Generation=m.generation
			if len(m.stack)>0 { f:=m.stack[len(m.stack)-1]; e.Host=f.Hostname; e.User=f.User; e.Depth=len(m.stack)-1 }
		}
	}
	data,err:=json.Marshal(e)
	if err==nil { err=s.appendAuditLocked(append(data,'\n'),durable) }
	if err!=nil { s.auditFailed=true; log.Printf("security audit write failed: %v",err) }
	return err
}

func (s *Server) openAudit() (*os.File,error) {
	return OpenPrivateFile(filepath.Join(s.socketDir,"security-audit.jsonl"),os.O_WRONLY|os.O_CREATE|os.O_APPEND)
}

// Recover only a positively observed child exit. The operator must specify
// a saved ancestor token; no arbitrary adoption or timeout recovery.
func (s *Server) handleRecover(req Request) Response {
	if req.TimeoutSec<1 || req.TimeoutSec>3600 || req.ExpectContext=="" { return Response{Error:"recovery requires an explicit saved parent token and valid timeout"} }
	s.mu.Lock()
	h:=s.handles[req.Name]
	if h==nil || h.state!=StateRunning || h.pty==nil || h.managed==nil || h.agentBusy {
		s.mu.Unlock(); return Response{Error:"recovery requires an idle running managed session"}
	}
	s.refreshManagedLocked(h,time.Now())
	m:=h.managed
	if !h.agentPoisoned || m.uncertainReason!="child_exited" {
		s.mu.Unlock(); return Response{Error:"only an observed idle child exit can be recovered; recreate other uncertain sessions"}
	}
	idx:=-1
	for i:=0;i<len(m.stack)-1;i++ { if m.stack[i].Token==req.ExpectContext { idx=i; break } }
	if idx<0 { s.mu.Unlock(); return Response{Error:"recovery token is not a saved ancestor"} }
	for i:=idx+1;i<len(m.stack);i++ {
		if !m.stack[i].ended { s.mu.Unlock(); return Response{Error:"not all skipped child exits were observed"} }
	}
	parent:=m.stack[idx]
	if parent.ended { s.mu.Unlock(); return Response{Error:"requested ancestor has also exited"} }
	if !managedPromptReady(h.terminalTail,parent.prompt) {
		s.mu.Unlock(); return Response{Error:"saved parent prompt not observed; no recovery input sent"}
	}
	h.agentBusy=true; m.transition="recovering"
	s.auditLocked(h,"context_recover","requested")
	l:=transitionLease{s:s,h:h,p:h.pty,name:req.Name,deadline:time.Now().Add(time.Duration(req.TimeoutSec)*time.Second)}
	s.mu.Unlock()
	success:=false
	defer func(){
		s.mu.Lock(); defer s.mu.Unlock()
		h.agentBusy=false; m.transition=""
		if !success { m.uncertainReason="recovery_failed"; s.auditLocked(h,"context_recover","failed") }
	}()
	if err:=l.probe(parent); err!=nil { return Response{Error:"parent verification failed; recreate session: "+err.Error()} }
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handles[req.Name]!=h || h.state!=StateRunning { return Response{Error:"session stopped during recovery"} }
	m.stack=m.stack[:idx+1]; m.token,m.prompt=parent.Token,parent.prompt; m.generation++
	h.agentPoisoned=false; m.uncertainReason=""
	s.refreshManagedLocked(h,time.Now())
	s.auditLocked(h,"context_recover","verified_parent")
	success=true
	status:=managedStatus(h)
	if m.expiryReason!="" { status.State="expired" } else { status.State="ready" }
	return Response{Success:true,Data:status}
}

func (c *Client) RecoverContext(name,token string,timeout int) (*ManagedStatus,error) {
	if timeout<1 || timeout>3600 { return nil,fmt.Errorf("invalid recovery timeout") }
	resp,err:=c.send(Request{Action:"context-recover",Name:name,ExpectContext:token,TimeoutSec:timeout})
	if err!=nil { return nil,err }
	return decodeManagedStatus(resp)
}
