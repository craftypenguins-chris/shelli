package daemon

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

func managedIdentity(t *testing.T) (string,string) {
	t.Helper()
	if runtime.GOOS != "linux" { t.Skip("managed contexts require Linux") }
	host, err := exec.Command("hostname").Output()
	if err != nil { t.Fatal(err) }
	user, err := exec.Command("id","-un").Output()
	if err != nil { t.Fatal(err) }
	return strings.TrimSpace(string(host)), strings.TrimSpace(string(user))
}

func createManaged(t *testing.T, c *Client, name, host, user, command string) *ManagedStatus {
	t.Helper()
	if _, err := c.Create(name, CreateOptions{Guarded:true, ExpectHost:host, ExpectUser:user, Command:command}); err != nil { t.Fatal(err) }
	status, err := c.ManagedContext(name)
	if err != nil || status == nil || status.State != "unbound" || status.InstanceID == "" { t.Fatalf("initial status: %+v %v",status,err) }
	return status
}

func waitManagedPrompt(t *testing.T,c *Client,name string,status *ManagedStatus) {
	t.Helper()
	waitForOutput(t,c,name,"shelli-ready-"+status.InstanceID+":")
}

func TestManagedContextBindingAndIsolation(t *testing.T) {
	host,user := managedIdentity(t)
	c,cleanup := setupTestServer(t)
	defer cleanup()
	a := createManaged(t,c,"managed-a",host,user,"")
	b := createManaged(t,c,"managed-b",host,user,"")
	if a.InstanceID == b.InstanceID { t.Fatal("duplicate instance") }
	if _,err := c.ShellExec("managed-a","printf MUST_NOT_RUN",5); err == nil { t.Fatal("unbound execution allowed") }
	if err := c.Send("managed-a","echo bypass",true); err == nil { t.Fatal("raw send allowed") }
	if _,err := c.Exec("managed-a",ExecOptions{Input:"echo bypass"}); err == nil { t.Fatal("legacy exec allowed") }
	if err := c.Clear("managed-a"); err == nil { t.Fatal("clear allowed") }
	if _,err := c.Create("managed-a",CreateOptions{IfNotExists:true}); err == nil { t.Fatal("unmanaged reuse allowed") }
	for _, item := range []struct{name string; status *ManagedStatus}{{"managed-a",a},{"managed-b",b}} {
		waitManagedPrompt(t,c,item.name,item.status)
		s,err := c.BindContext(item.name,5)
		if err != nil || s == nil || s.State != "ready" || s.Generation != 1 || s.Hostname != host || s.User != user { t.Fatalf("bind %s: %+v %v",item.name,s,err) }
		if _,err := c.BindContext(item.name,5); err == nil { t.Fatal("rebind allowed") }
	}
	a,_ = c.ManagedContext("managed-a")
	b,_ = c.ManagedContext("managed-b")
	if a.Token == b.Token { t.Fatal("independent sessions share token") }
	result,err := c.ShellExecGuarded("managed-a","printf MUST_NOT_RUN",5,ShellGuard{Context:b.Token})
	if err != nil || result == nil || !result.GuardRejected || result.ExitCode != 125 || result.Output != "" { t.Fatalf("cross-session guard: %+v %v",result,err) }
	result,err = c.ShellExec("managed-a","cd /; export SHELLI_MANAGED_TEST=alpha",5)
	if err != nil || result.ExitCode != 0 { t.Fatalf("state: %+v %v",result,err) }
	done := make(chan error,1)
	go func(){ _,err := c.ShellExec("managed-a","sleep 2",5); done <- err }()
	deadline := time.Now().Add(time.Second)
	for {
		s,err := c.ManagedContext("managed-a")
		if err != nil { t.Fatal(err) }
		if s.State == "executing" { break }
		if time.Now().After(deadline) { t.Fatal("task did not start") }
		time.Sleep(10*time.Millisecond)
	}
	if _,err := c.ShellExec("managed-a","true",5); err == nil { t.Fatal("concurrent same-session command accepted") }
	if err := c.Kill("managed-a"); err == nil { t.Fatal("kill during managed operation allowed") }
	result,err = c.ShellExec("managed-b",`printf '%s' "${SHELLI_MANAGED_TEST-unset}"`,5)
	if err != nil || result.ExitCode != 0 || result.Output != "unset" { t.Fatalf("other session: %+v %v",result,err) }
	if err := <-done; err != nil { t.Fatal(err) }
	result,err = c.ShellExec("managed-a",`printf '%s:%s' "$PWD" "$SHELLI_MANAGED_TEST"`,5)
	if err != nil || result.Output != "/:alpha" { t.Fatalf("persistent state: %+v %v",result,err) }
	// Break the identity probe inside A; automatic guard must fail closed.
	result,err = c.ShellExec("managed-a","PATH=/nonexistent",5)
	if err != nil || result.ExitCode != 0 { t.Fatalf("change PATH: %+v %v",result,err) }
	result,err = c.ShellExec("managed-a","printf MUST_NOT_RUN",5)
	if err != nil || !result.GuardRejected || strings.Contains(result.Output,"MUST_NOT_RUN") { t.Fatalf("automatic guard: %+v %v",result,err) }
	a,_ = c.ManagedContext("managed-a")
	if a.State != "uncertain" { t.Fatalf("expected quarantine: %+v",a) }
	if _,err := c.ShellExec("managed-a","true",5); err == nil { t.Fatal("quarantine bypass") }
	result,err = c.ShellExec("managed-b","printf still-ready",5)
	if err != nil || result.Output != "still-ready" { t.Fatalf("isolation: %+v %v",result,err) }
}

func TestManagedReadinessAndWrongIdentity(t *testing.T) {
	host,user := managedIdentity(t)
	c,cleanup := setupTestServer(t)
	defer cleanup()
	s := createManaged(t,c,"not-ready",host,user,"sleep 4; @SHELLI_BASH@")
	if _,err := c.BindContext("not-ready",1); err == nil || !strings.Contains(err.Error(),"not ready") { t.Fatalf("early bind: %v",err) }
	current,err := c.ManagedContext("not-ready")
	if err != nil || current.State != "unbound" { t.Fatalf("early bind changed state: %+v %v",current,err) }
	_ = s
	wrong := createManaged(t,c,"wrong-host","not-the-real-host",user,"")
	waitManagedPrompt(t,c,"wrong-host",wrong)
	if _,err := c.BindContext("wrong-host",5); err == nil { t.Fatal("wrong host bound") }
	current,err = c.ManagedContext("wrong-host")
	if err != nil || current.State != "uncertain" { t.Fatalf("wrong identity state: %+v %v",current,err) }
	if _,err := c.Create("bad",CreateOptions{Guarded:true,ExpectHost:host,ExpectUser:user,Command:"bash"}); err == nil { t.Fatal("missing bootstrap marker accepted") }
}

func TestManagedPromptRequiresExactSuffix(t *testing.T) {
	prompt := "shelli-ready-123:"
	for _, input := range []string{"Password: ",prompt+"\r\nPassword: ",prompt+"\r\n", "shelli-ready-other:"} {
		if managedPromptReady(input,prompt) { t.Fatalf("false readiness: %q",input) }
	}
	if !managedPromptReady("\x1b[?2004h"+prompt,prompt) { t.Fatal("valid marker not recognized") }
}
