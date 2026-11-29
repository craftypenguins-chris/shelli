package daemon

import (
	"strings"
	"testing"
	"time"
)

func TestManagedNestedShellTransition(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	initial:=createManaged(t,c,"transition-test",host,user,"")
	waitManagedPrompt(t,c,"transition-test",initial)
	initial,err:=c.BindContext("transition-test",5)
	if err!=nil { t.Fatal(err) }
	if _,err:=c.LeaveContext("transition-test",2); err==nil { t.Fatal("left initial shell") }
	result,err:=c.ShellExec("transition-test","cd /; export SHELLI_PARENT=original",5)
	if err!=nil || result.ExitCode!=0 { t.Fatalf("prepare parent: %+v %v",result,err) }
	child,err:=c.EnterContext("transition-test","shell","",false,10)
	if err!=nil { t.Fatal(err) }
	if child.Depth!=1 || child.Generation!=2 || child.Token==initial.Token || len(child.Stack)!=2 || child.Stack[0].Token!=initial.Token { t.Fatalf("child: %+v",child) }
	result,err=c.ShellExecGuarded("transition-test","printf MUST_NOT_RUN",5,ShellGuard{Context:initial.Token})
	if err!=nil || !result.GuardRejected || result.Output!="" { t.Fatalf("stale parent: %+v %v",result,err) }
	result,err=c.ShellExec("transition-test","export SHELLI_PARENT=child",5)
	if err!=nil || result.ExitCode!=0 { t.Fatalf("child state: %+v %v",result,err) }
	grandchild,err:=c.EnterContext("transition-test","shell","",false,10)
	if err!=nil || grandchild.Depth!=2 || grandchild.Generation!=3 { t.Fatalf("grandchild: %+v %v",grandchild,err) }
	back,err:=c.LeaveContext("transition-test",10)
	if err!=nil || back.Token!=child.Token || back.Depth!=1 || back.Generation!=4 { t.Fatalf("return child: %+v %v",back,err) }
	back,err=c.LeaveContext("transition-test",10)
	if err!=nil || back.Token!=initial.Token || back.Depth!=0 || back.Generation!=5 { t.Fatalf("return initial: %+v %v",back,err) }
	result,err=c.ShellExec("transition-test","printf '%s:%s' \"$PWD\" \"$SHELLI_PARENT\"",5)
	if err!=nil || result.Output!="/:original" { t.Fatalf("parent state: %+v %v",result,err) }
}

func TestUnexpectedChildExitCannotFallThrough(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	initial:=createManaged(t,c,"unexpected-child",host,user,"")
	waitManagedPrompt(t,c,"unexpected-child",initial)
	if _,err:=c.BindContext("unexpected-child",5); err!=nil { t.Fatal(err) }
	child,err:=c.EnterContext("unexpected-child","shell","",false,10)
	if err!=nil { t.Fatal(err) }
	// TMOUT exits this disposable interactive child while it is idle.
	r,err:=c.ShellExec("unexpected-child","TMOUT=1",5)
	if err!=nil || r.ExitCode!=0 { t.Fatalf("configure child: %+v %v",r,err) }
	deadline:=time.Now().Add(8*time.Second)
	for {
		raw,_,err:=c.Read("unexpected-child","all",0,0)
		if err!=nil { t.Fatal(err) }
		if strings.Contains(raw,"timed out waiting for input") && strings.HasSuffix(raw,"shelli-ready-"+initial.InstanceID+":") { break }
		if time.Now().After(deadline) { t.Fatal("child did not exit into parent") }
		time.Sleep(100*time.Millisecond)
	}
	r,err=c.ShellExec("unexpected-child","printf MUST_NOT_RUN",5)
	if err!=nil || !r.GuardRejected || r.ExitCode!=125 || strings.Contains(r.Output,"MUST_NOT_RUN") { t.Fatalf("unexpected exit guard: %+v %v",r,err) }
	status,err:=c.ManagedContext("unexpected-child")
	if err!=nil || status.State!="uncertain" || status.Token!=child.Token || status.Depth!=1 { t.Fatalf("unexpected exit status: %+v %v",status,err) }
	if _,err:=c.LeaveContext("unexpected-child",2); err==nil { t.Fatal("uncertain session allowed leave") }
}

func TestTransitionIdentityRules(t *testing.T) {
	parent:="host|user|1000|123|boot|pid:[1]|mnt:[2]"
	root:="host|root|0|456|boot|pid:[1]|mnt:[2]"
	container:="container|root|0|7|boot|pid:[3]|mnt:[4]"
	probe:="container|root|0|8|boot|pid:[3]|mnt:[4]"
	if !validChild("sudo",parent,root,"") { t.Fatal("valid sudo rejected") }
	if validChild("sudo",parent,container,"") || validChild("sudo",parent,parent,"") { t.Fatal("invalid sudo accepted") }
	if !validChild("docker",root,container,probe) { t.Fatal("valid container rejected") }
	if validChild("docker",root,container,root) || validChild("docker",root,root,root) { t.Fatal("invalid container accepted") }
	if !validChild("shell",parent,"host|user|1000|124|boot|pid:[1]|mnt:[2]","") || validChild("shell",parent,root,"") { t.Fatal("nested shell identity rules") }
}
