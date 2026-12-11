package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOperationPolicyConfig(t *testing.T) {
	dir:=privateTestDir(t)
	path:=filepath.Join(dir,"daemon.json")
	t.Setenv("SHELLI_DAEMON_CONFIG",path)
	for _,fixture:=range []string{
		"{\"policy\":null}",
		"{\"policy\":{\"max_sessions\":0}}",
		"{\"policy\":{\"max_exec_seconds\":3601}}",
		"{\"policy\":{\"max_task_seconds\":86401}}",
		"{\"policy\":{\"unknown\":true}}",
		"{\"audit_max_bytes\":4095}",
	} {
		if err:=os.WriteFile(path,[]byte(fixture),0600); err!=nil { t.Fatal(err) }
		if _,err:=LoadDaemonConfiguration(); err==nil { t.Fatal("invalid policy accepted") }
	}
	if err:=os.WriteFile(path,[]byte("{\"policy\":{\"require_guarded\":true,\"max_sessions\":2},\"audit_required\":true}"),0600); err!=nil { t.Fatal(err) }
	cfg,err:=LoadDaemonConfiguration()
	if err!=nil || !cfg.Settings.Policy.RequireGuarded || cfg.Settings.Policy.MaxSessions!=2 || cfg.Settings.Policy.MaxExecSeconds!=3600 || !cfg.Settings.AuditRequired { t.Fatalf("policy: %+v %v",cfg,err) }
}

func TestAuditRotationAndStrictAdmission(t *testing.T) {
	dir:=privateTestDir(t)
	cfg:=DaemonConfiguration{Settings:DaemonSettings{Policy:defaultOperationPolicy(),AuditMaxBytes:4096,AuditRequired:true}}
	s,err:=NewServer(WithSocketDir(dir),WithDaemonConfiguration(cfg,BuildIdentity{}))
	if err!=nil { t.Fatal(err) }
	s.auditFile,err=s.openAudit()
	if err!=nil { t.Fatal(err) }
	defer func(){ if s.auditFile!=nil { s.auditFile.Close() } }()
	h:=&sessionHandle{name:"fixture",command:"secret-command-fixture",managed:&managedContext{instance:"fixture-instance",token:"secret-token-fixture"}}
	for i:=0;i<100;i++ { if !s.admitAuditLocked(h,"framed_execution") { t.Fatal("healthy audit denied") } }
	if s.auditRotations==0 || s.auditFailed { t.Fatal("audit did not rotate cleanly") }
	for _,suffix:=range []string{"",".1"} {
		path:=filepath.Join(dir,"security-audit.jsonl"+suffix)
		info,err:=os.Stat(path)
		if err!=nil || info.Size()>4096 || info.Mode().Perm()!=0600 { t.Fatalf("audit file: %v %v",info,err) }
		data,err:=os.ReadFile(path)
		if err!=nil { t.Fatal(err) }
		if strings.Contains(string(data),"secret-") { t.Fatal("audit contains command or token") }
		for _,line:=range strings.Split(strings.TrimSpace(string(data)),"\n") {
			var e securityEvent
			if err=json.Unmarshal([]byte(line),&e); err!=nil || e.Result!="admitted" || e.Session!="fixture" { t.Fatalf("invalid audit event: %+v %v",e,err) }
		}
	}
	// An actual write failure latches strict admission even if the
	// destination later appears healthy; cleanup APIs remain independent.
	if err=s.auditFile.Close(); err!=nil { t.Fatal(err) }
	if s.admitAuditLocked(h,"framed_execution") || !s.auditFailed { t.Fatal("strict audit failed open") }
	s.auditFile,err=s.openAudit()
	if err!=nil { t.Fatal(err) }
	if s.admitAuditLocked(h,"framed_execution") { t.Fatal("audit failure latch cleared unexpectedly") }
}

func TestPolicyDenialDoesNotPoisonSession(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	// Integration coverage for the configured daemon is in the cumulative
	// lifecycle CLI fixture. Here verify policy helper counters independently.
	dir:=privateTestDir(t)
	p:=defaultOperationPolicy(); p.MaxSessions=1; p.MaxActiveOperations=1
	cfg:=DaemonConfiguration{Settings:DaemonSettings{Policy:p}}
	s,err:=NewServer(WithSocketDir(dir),WithDaemonConfiguration(cfg,BuildIdentity{}))
	if err!=nil { t.Fatal(err) }
	if !s.sessionCapacityLocked() || !s.activeOperationCapacityLocked() { t.Fatal("empty capacity denied") }
	s.handles["fixture"]=&sessionHandle{state:StateRunning,agentBusy:true}
	if s.sessionCapacityLocked() || s.activeOperationCapacityLocked() { t.Fatal("capacity not enforced") }
	s.handles["fixture"].state=StateStopped; s.handles["fixture"].agentBusy=false
	if !s.sessionCapacityLocked() || !s.activeOperationCapacityLocked() { t.Fatal("released capacity not reusable") }
	if _,err=c.Create("policy-default",CreateOptions{Guarded:true,ExpectHost:host,ExpectUser:user}); err!=nil { t.Fatal(err) }
}
