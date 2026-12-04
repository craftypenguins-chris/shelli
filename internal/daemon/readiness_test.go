package daemon

import (
	"context"
	"strings"
	"testing"
	"time"
)

func waitReadiness(t *testing.T,c *Client,name,want string) *ManagedStatus {
	t.Helper()
	deadline:=time.Now().Add(6*time.Second)
	for {
		st,err:=c.ManagedContext(name)
		if err!=nil || st==nil { t.Fatalf("status: %+v %v",st,err) }
		if st.Readiness==want { return st }
		if time.Now().After(deadline) { t.Fatalf("expected readiness %s, got %+v",want,st) }
		time.Sleep(25*time.Millisecond)
	}
}

func TestStartupReadinessAndPinnedBind(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	name:="readiness-delayed"
	// Simulates a banner/prompt followed by externally completed auth.
	// No real credential is requested or supplied.
	if _,err:=c.Create(name,CreateOptions{Guarded:true,ExpectHost:host,ExpectUser:user,ReadyTimeout:10,
		Command:"printf 'Enter password: '; sleep 1; exec @SHELLI_BASH@"}); err!=nil { t.Fatal(err) }
	st:=waitReadiness(t,c,name,"authentication_pending")
	if st.State!="unbound" || st.Token!="" || st.ReadinessHint!="authentication_prompt_observed" { t.Fatalf("authentication state: %+v",st) }
	if _,err:=c.BindContext(name,2); err==nil { t.Fatal("bound before exact prompt") }
	if _,err:=c.ShellExec(name,"printf SHOULD_NOT_RUN",2); err==nil { t.Fatal("executed during startup") }
	st,err:=c.WaitReady(context.Background(),name,8,false)
	if err!=nil || st.Readiness!="prompt_ready" || st.State!="unbound" { t.Fatalf("wait: %+v %v",st,err) }
	resp,err:=c.send(Request{Action:"context-bind-instance",Name:name,ExpectedInstance:"wrong",TimeoutSec:3})
	if err!=nil || resp.Success { t.Fatalf("wrong instance bind: %+v %v",resp,err) }
	bound,err:=c.WaitReady(context.Background(),name,5,true)
	if err!=nil || bound.Token=="" || bound.InstanceID!=st.InstanceID || bound.State!="ready" { t.Fatalf("bind: %+v %v",bound,err) }
	waitReadiness(t,c,name,"verified")
	if _,err:=c.WaitReady(context.Background(),name,3,true); err==nil { t.Fatal("repeat bind accepted") }
	out,err:=c.ShellExec(name,"printf healthy",3)
	if err!=nil || out.Output!="healthy" { t.Fatalf("execution: %+v %v",out,err) }
}

func TestStartupTimeoutAndLatePrompt(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	name:="readiness-timeout"
	if _,err:=c.Create(name,CreateOptions{Guarded:true,ExpectHost:host,ExpectUser:user,ReadyTimeout:1,
		Command:"printf 'Enter password: '; sleep 2; exec @SHELLI_BASH@"}); err!=nil { t.Fatal(err) }
	st:=waitReadiness(t,c,name,"timed_out")
	if st.State!="uncertain" || st.UncertainReason!="startup_readiness_timeout" { t.Fatalf("timeout: %+v",st) }
	waitForOutput(t,c,name,"shelli-ready-"+st.InstanceID+":")
	st=waitReadiness(t,c,name,"timed_out")
	if _,err:=c.BindContext(name,3); err==nil { t.Fatal("late prompt reopened timed-out session") }
	if _,err:=c.WaitReady(context.Background(),name,3,true); err==nil { t.Fatal("wait bound timed-out session") }
}

func TestStartupLauncherFailure(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	name:="readiness-denied"
	if _,err:=c.Create(name,CreateOptions{Guarded:true,ExpectHost:host,ExpectUser:user,
		Command:"printf 'Permission denied\n'; exit 23; @SHELLI_BASH@"}); err!=nil { t.Fatal(err) }
	deadline:=time.Now().Add(5*time.Second)
	for {
		st,err:=c.ManagedContext(name)
		if err!=nil { t.Fatal(err) }
		if st.State=="stopped" {
			if st.Readiness!="closed" || st.StopReason!="startup_connection_or_authentication_ended" ||
				st.LauncherExitCode==nil || *st.LauncherExitCode!=23 { t.Fatalf("launcher failure: %+v",st) }
			break
		}
		if time.Now().After(deadline) { t.Fatalf("launcher not reaped: %+v",st) }
		time.Sleep(25*time.Millisecond)
	}
	if _,err:=c.WaitReady(context.Background(),name,5,true); err==nil { t.Fatal("stopped session bound") }
}

func TestManagedConnectionLossDuringTask(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	name:="readiness-disconnect"
	st:=createManaged(t,c,name,host,user,"")
	waitManagedPrompt(t,c,name,st)
	if _,err:=c.BindContext(name,5); err!=nil { t.Fatal(err) }
	// Exit the disposable Bash before it can send a completion frame.
	task,err:=c.StartTask(name,"printf disconnect; exit 42",10,ShellGuard{})
	if err!=nil { t.Fatal(err) }
	outcome:=waitTaskState(t,c,task.ID)
	if outcome.State!="unknown" || outcome.ExitCode!=nil { t.Fatalf("lost task invented outcome: %+v",outcome) }
	st=waitReadiness(t,c,name,"closed")
	if st.State!="stopped" && st.UncertainReason!="transport_lost" && st.UncertainReason!="command_uncertain" { t.Fatalf("lost transport: %+v",st) }
	if _,err:=c.ShellExec(name,"printf MUST_NOT_RUN",3); err==nil { t.Fatal("execution after disconnect") }
	if _,err:=c.MachineProbe(name,1,3,ShellGuard{}); err==nil { t.Fatal("machine operation after disconnect") }
	page,err:=c.TaskOutput(task.ID,0)
	if err!=nil || !strings.Contains(string(page.Data),"disconnect") { t.Fatalf("retained output: %q %v",page.Data,err) }
}
