package daemon

import (
	"fmt"
)

// OperationPolicy controls admission to Shelli APIs. It is not a sandbox
// for the arbitrary shell code or local OS identity admitted by those APIs.
type OperationPolicy struct {
	AllowFilesystemWrites bool `json:"allow_filesystem_writes"`
	RequireGuarded bool `json:"require_guarded"`
	DenySudo bool `json:"deny_sudo"`
	DenyDocker bool `json:"deny_docker"`
	DenyInteractive bool `json:"deny_interactive"`
	MaxSessions int `json:"max_sessions"`
	MaxActiveOperations int `json:"max_active_operations"`
	MaxExecSeconds int `json:"max_exec_seconds"`
	MaxTaskSeconds int `json:"max_task_seconds"`
	MaxPrivilegeTTLSeconds int `json:"max_privilege_ttl_seconds"`
	MaxPrivilegeIdleSeconds int `json:"max_privilege_idle_seconds"`
	MaxContextDepth int `json:"max_context_depth"`
}

func defaultOperationPolicy() OperationPolicy {
	return OperationPolicy{MaxSessions:256,MaxActiveOperations:64,MaxExecSeconds:3600,MaxTaskSeconds:86400,MaxPrivilegeTTLSeconds:86400,MaxPrivilegeIdleSeconds:86400,MaxContextDepth:32}
}

func (p OperationPolicy) Validate() error {
	for _,v:=range []struct{name string; value,limit int}{
		{"max_sessions",p.MaxSessions,4096},
		{"max_active_operations",p.MaxActiveOperations,4096},
		{"max_exec_seconds",p.MaxExecSeconds,3600},
		{"max_task_seconds",p.MaxTaskSeconds,86400},
		{"max_privilege_ttl_seconds",p.MaxPrivilegeTTLSeconds,86400},
		{"max_privilege_idle_seconds",p.MaxPrivilegeIdleSeconds,86400},
		{"max_context_depth",p.MaxContextDepth,128},
	} {
		if v.value<1 || v.value>v.limit { return fmt.Errorf("policy %s must be 1–%d",v.name,v.limit) }
	}
	return nil
}

func (s *Server) operationPolicy() OperationPolicy {
	if s.configuration!=nil && s.configuration.Settings.Policy.MaxSessions!=0 { return s.configuration.Settings.Policy }
	return defaultOperationPolicy()
}

// All admission checks and the subsequent reservation occur under Server.mu.
func (s *Server) denyPolicyLocked(h *sessionHandle,reason string) Response {
	s.auditLocked(h,"policy_denied",reason)
	return Response{Error:"operation policy denied: "+reason}
}

func (s *Server) activeOperationCapacityLocked() bool {
	n:=0
	for _,h:=range s.handles { if h.agentBusy { n++ } }
	return n<s.operationPolicy().MaxActiveOperations
}

func (s *Server) sessionCapacityLocked() bool {
	n:=0
	for _,h:=range s.handles { if h.state==StateRunning || h.cmd!=nil { n++ } }
	return n<s.operationPolicy().MaxSessions
}
