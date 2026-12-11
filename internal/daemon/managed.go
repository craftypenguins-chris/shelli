package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

)

// All mutable managed state is owned by Server.mu.
type managedContext struct {
	writeGrantGeneration int
	writeGrantUntil time.Time
	profile *ProfileDefaults
	instance, expectedHost, expectedUser, prompt, token string
	generation int
	readyDeadline time.Time
	stack []ContextFrame
	transition string
	markerTail string
	uncertainReason string
	expiryReason string
}

type ManagedStatus struct {
	FilesystemWriteGranted bool `json:"filesystem_write_granted"`
	FilesystemWriteGrantUntil *time.Time `json:"filesystem_write_grant_until,omitempty"`
	HistoryFailed bool `json:"history_failed,omitempty"`
	Profile *ProfileDefaults `json:"profile,omitempty"`
	InstanceID string `json:"instance_id"`
	State string `json:"state"`
	Readiness string `json:"readiness"`
	ReadinessHint string `json:"readiness_hint,omitempty"`
	ReadyDeadline *time.Time `json:"ready_deadline,omitempty"`
	StopReason string `json:"stop_reason,omitempty"`
	LauncherExitCode *int `json:"launcher_exit_code,omitempty"`
	LauncherCleanupPending bool `json:"launcher_cleanup_pending,omitempty"`
	ExpectedHost string `json:"expected_host"`
	ExpectedUser string `json:"expected_user"`
	Token string `json:"token,omitempty"`
	Hostname string `json:"hostname,omitempty"`
	User string `json:"user,omitempty"`
	UID string `json:"uid,omitempty"`
	ShellPID string `json:"shell_pid,omitempty"`
	BootID string `json:"boot_id,omitempty"`
	PIDNamespace string `json:"pid_namespace,omitempty"`
	MountNamespace string `json:"mount_namespace,omitempty"`
	Generation int `json:"generation"`
	Depth int `json:"depth"`
	ActiveTask string `json:"active_task,omitempty"`
	Stack []ContextFrame `json:"stack,omitempty"`
	UncertainReason string `json:"uncertain_reason,omitempty"`
	ExpiryReason string `json:"expiry_reason,omitempty"`
}

func recoverManaged(meta *SessionMeta) *managedContext {
	if !meta.Managed { return nil }
	return &managedContext{profile:meta.Profile,instance:meta.InstanceID, expectedHost:meta.ExpectedHost, expectedUser:meta.ExpectedUser}
}

func managedPromptReady(raw, prompt string) bool {
	return prompt != "" && strings.HasSuffix(raw, prompt)
}

func validManagedToken(token, host, user string) bool {
	fields := strings.Split(token, "|")
	if len(fields) != 7 || strings.ContainsAny(token, "\r\n\x00") || fields[0] != host || fields[1] != user { return false }
	for _, field := range fields { if field == "" { return false } }
	return true
}

func managedStatus(h *sessionHandle) *ManagedStatus {
	m := h.managed
	if m == nil { return nil }
	status := &ManagedStatus{Profile:m.profile,InstanceID:m.instance, ExpectedHost:m.expectedHost, ExpectedUser:m.expectedUser, Token:m.token, Generation:m.generation}
	if filesystemGrantActive(h,time.Now()) { status.FilesystemWriteGranted=true; until:=m.writeGrantUntil; status.FilesystemWriteGrantUntil=&until }
	status.ActiveTask=h.activeTask
	status.HistoryFailed=h.historyFailed
	status.Readiness,status.ReadinessHint=readinessState(h)
	status.StopReason=h.stopReason
	status.LauncherExitCode=h.launcherExitCode
	status.LauncherCleanupPending=h.cmd!=nil && (h.state==StateStopped || h.transportLost)
	if !m.readyDeadline.IsZero() && m.token=="" { d:=m.readyDeadline; status.ReadyDeadline=&d }
	status.UncertainReason=m.uncertainReason
	status.ExpiryReason=m.expiryReason
	status.Stack = append([]ContextFrame(nil),m.stack...)
	if len(m.stack)>0 { status.Depth=len(m.stack)-1 }
	switch {
	case h.state != StateRunning: status.State = "stopped"
	case h.agentPoisoned: status.State = "uncertain"
	case m.transition != "": status.State = m.transition
	case h.agentBusy: status.State = "executing"
	case m.expiryReason != "": status.State = "expired"
	case m.token == "": status.State = "unbound"
	default: status.State = "ready"
	}
	if fields := strings.Split(m.token, "|"); len(fields) == 7 {
		status.Hostname, status.User, status.UID, status.ShellPID = fields[0], fields[1], fields[2], fields[3]
		status.BootID, status.PIDNamespace, status.MountNamespace = fields[4], fields[5], fields[6]
	}
	return status
}

func (s *Server) handleManagedStatus(name string) Response {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.handles[name]
	if h == nil { return Response{Error:fmt.Sprintf("session %q not found", name)} }
	s.refreshManagedLocked(h,time.Now())
	return Response{Success:true, Data:managedStatus(h)}
}

func (c *Client) ManagedContext(name string) (*ManagedStatus, error) {
	resp, err := c.send(Request{Action:"context-managed", Name:name})
	if err != nil { return nil, err }
	if !resp.Success && resp.Error == "unknown action" { return nil, nil }
	return decodeManagedStatus(resp)
}

func (c *Client) BindContext(name string, timeout int) (*ManagedStatus, error) {
	if timeout < 1 || timeout > 3600 { return nil, fmt.Errorf("invalid bind timeout") }
	resp, err := c.send(Request{Action:"context-bind", Name:name, TimeoutSec:timeout})
	if err != nil { return nil, err }
	return decodeManagedStatus(resp)
}

func decodeManagedStatus(resp *Response) (*ManagedStatus, error) {
	if !resp.Success { return nil, fmt.Errorf("%s", resp.Error) }
	if resp.Data == nil { return nil, nil }
	var status *ManagedStatus
	data, err := json.Marshal(resp.Data)
	if err != nil { return nil, err }
	if err := json.Unmarshal(data, &status); err != nil { return nil, err }
	return status, nil
}
