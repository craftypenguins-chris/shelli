package daemon

import (
	"fmt"
	"time"
)

const MaxFSWriteGrantSeconds = 900

// Grant is local API authorization, never a remote OS permission change.
// The generation and deadline are checked again by future write admission.
func filesystemGrantActive(h *sessionHandle,now time.Time) bool {
	m:=h.managed
	return m!=nil && m.generation>0 && m.writeGrantGeneration==m.generation &&
		now.Before(m.writeGrantUntil) && h.state==StateRunning && !h.transportLost &&
		!h.agentPoisoned && m.token!="" && m.expiryReason=="" && expiredContext(m,now,h.agentBusy)==""
}

func (s *Server) refreshFilesystemGrantLocked(h *sessionHandle,now time.Time) {
	m:=h.managed
	if m==nil || m.writeGrantGeneration==0 { return }
	if !filesystemGrantActive(h,now) {
		m.writeGrantGeneration=0
		m.writeGrantUntil=time.Time{}
		s.auditLocked(h,"filesystem_write_grant","invalidated")
	}
}

func (s *Server) handleFilesystemGrant(req Request) Response {
	if req.ExpectedInstance=="" || !validMachinePin(req.ExpectedInstance,req.ExpectedGeneration) || req.ExpectContext=="" {
		return Response{Error:"INVALID_CONTEXT: exact instance, generation and context token required"}
	}
	grant:=req.Action=="filesystem-grant-write"
	if (grant && (req.TTLSeconds<1 || req.TTLSeconds>MaxFSWriteGrantSeconds)) || (!grant && req.TTLSeconds!=0) { return Response{Error:"INVALID_REQUEST: grant duration must be 1–900 seconds"} }
	s.mu.Lock()
	defer s.mu.Unlock()
	h:=s.handles[req.Name]
	if h==nil || h.managed==nil { return Response{Error:"NOT_READY: guarded session required"} }
	s.refreshManagedLocked(h,time.Now())
	m:=h.managed
	if m.instance!=req.ExpectedInstance || m.generation!=req.ExpectedGeneration || m.token!=req.ExpectContext { return Response{Error:"CONTEXT_MISMATCH"} }
	if !grant {
		m.writeGrantGeneration=0
		m.writeGrantUntil=time.Time{}
		s.auditLocked(h,"filesystem_write_grant","revoked")
		return Response{Success:true,Data:managedStatus(h)}
	}
	if !s.operationPolicy().AllowFilesystemWrites { return s.denyPolicyLocked(h,"filesystem_writes_disabled") }
	if s.stopping || h.state!=StateRunning || h.transportLost || h.pty==nil || h.agentBusy || h.agentPoisoned || h.privateMode || m.expiryReason!="" || len(m.stack)==0 || !managedPromptReady(h.terminalTail,m.prompt) {
		return Response{Error:"NOT_READY: healthy idle bound context required"}
	}
	if filesystemGrantActive(h,time.Now()) { return Response{Error:"write grant already active; explicitly revoke before granting again"} }
	if !s.admitAuditLocked(h,"filesystem_write_grant") { return Response{Error:"required admission audit unavailable"} }
	now:=time.Now()
	until:=now.Add(time.Duration(req.TTLSeconds)*time.Second)
	// Never grant beyond an elevated ancestor's absolute authorization.
	for _,f:=range m.stack {
		if !f.ExpiresAt.IsZero() && f.ExpiresAt.Before(until) { until=f.ExpiresAt }
	}
	if !now.Before(until) || expiredContext(m,now,false)!="" { return Response{Error:"NOT_READY: privilege expired"} }
	m.writeGrantGeneration=m.generation
	m.writeGrantUntil=until
	s.auditLocked(h,"filesystem_write_grant","granted")
	return Response{Success:true,Data:managedStatus(h)}
}

func (c *Client) FilesystemWriteGrant(name,instance string,generation int,token string,seconds int,revoke bool)(*ManagedStatus,error) {
	if instance=="" || !validMachinePin(instance,generation) || token=="" { return nil,fmt.Errorf("INVALID_CONTEXT: exact instance, generation and context token required") }
	action:="filesystem-grant-write"
	if revoke { action="filesystem-revoke-write" }
	resp,err:=c.send(Request{Action:action,Name:name,ExpectedInstance:instance,ExpectedGeneration:generation,ExpectContext:token,TTLSeconds:seconds})
	if err!=nil { return nil,err }
	return decodeManagedStatus(resp)
}
