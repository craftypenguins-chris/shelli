package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrivilegePolicy(t *testing.T) {
	ttl,idle,err:=privilegeLimits("sudo",0,0)
	if err!=nil || ttl!=30*time.Minute || idle!=10*time.Minute { t.Fatalf("defaults: %v %v %v",ttl,idle,err) }
	if _,_,err:=privilegeLimits("shell",1,0); err==nil { t.Fatal("shell accepted privilege TTL") }
	now:=time.Now()
	m:=&managedContext{stack:[]ContextFrame{
		{Kind:"initial"},
		{Kind:"sudo",ExpiresAt:now.Add(5*time.Second),IdleSeconds:2,LastActivity:now},
		{Kind:"docker",ExpiresAt:now.Add(time.Hour),IdleSeconds:60,LastActivity:now},
	}}
	if got:=expiredContext(m,now.Add(time.Second),false); got!="" { t.Fatal(got) }
	if got:=expiredContext(m,now.Add(3*time.Second),false); got!="privilege_idle_expired" { t.Fatal(got) }
	if got:=expiredContext(m,now.Add(3*time.Second),true); got!="" { t.Fatalf("active operation counted as idle: %s",got) }
	if got:=expiredContext(m,now.Add(6*time.Second),true); got!="privilege_lifetime_expired" { t.Fatal(got) }
	touchContexts(m,now.Add(time.Second))
	if !m.stack[1].LastActivity.Equal(now.Add(time.Second)) { t.Fatal("activity not refreshed") }
	m.expiryReason="privilege_idle_expired"
	touchContexts(m,now.Add(4*time.Second))
	if !m.stack[1].LastActivity.Equal(now.Add(time.Second)) { t.Fatal("expired authorization renewed") }
}

func TestIdleExitRecoveryRequiresSavedAncestor(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	initial:=createManaged(t,c,"recovery-test",host,user,"")
	waitManagedPrompt(t,c,"recovery-test",initial)
	initial,err:=c.BindContext("recovery-test",5)
	if err!=nil { t.Fatal(err) }
	child,err:=c.EnterContext("recovery-test","shell","",false,10)
	if err!=nil { t.Fatal(err) }
	r,err:=c.ShellExec("recovery-test","TMOUT=1",5)
	if err!=nil || r.ExitCode!=0 { t.Fatalf("idle setup: %+v %v",r,err) }
	deadline:=time.Now().Add(8*time.Second)
	for {
		s,err:=c.ManagedContext("recovery-test")
		if err!=nil { t.Fatal(err) }
		raw,_,err:=c.Read("recovery-test","all",0,0)
		if err!=nil { t.Fatal(err) }
		if s.State=="uncertain" && s.UncertainReason=="child_exited" && strings.HasSuffix(raw,"shelli-ready-"+initial.InstanceID+":") { break }
		if time.Now().After(deadline) { t.Fatalf("idle detection failed: %+v",s) }
		time.Sleep(100*time.Millisecond)
	}
	if _,err:=c.RecoverContext("recovery-test",child.Token,5); err==nil { t.Fatal("recovered exited child") }
	if _,err:=c.RecoverContext("recovery-test","not-a-saved-token",5); err==nil { t.Fatal("arbitrary token accepted") }
	s,err:=c.RecoverContext("recovery-test",initial.Token,5)
	if err!=nil || s.State!="ready" || s.Depth!=0 || s.Generation!=3 || s.Token!=initial.Token { t.Fatalf("recovery: %+v %v",s,err) }
	r,err=c.ShellExec("recovery-test","printf recovered",5)
	if err!=nil || r.Output!="recovered" { t.Fatalf("recovered execution: %+v %v",r,err) }
	if _,err:=c.ShellExec("recovery-test","sleep 4",1); err==nil { t.Fatal("expected timeout") }
	if _,err:=c.RecoverContext("recovery-test",initial.Token,5); err==nil { t.Fatal("ambiguous command timeout recovered") }
}

func TestSimulatedSudoDenialAndTimeout(t *testing.T) {
	host,user:=managedIdentity(t)
	if os.Geteuid()==0 { t.Skip("sudo transition requires non-root parent") }
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	for _,tc:=range []struct{name,script string; timeout int; expected string}{
		{"denied","#!/bin/sh\nexit 1\n",5,"ready"},
		{"timeout","#!/bin/sh\nsleep 4\nexit 1\n",1,"uncertain"},
	} {
		t.Run(tc.name,func(t *testing.T){
			dir:=privateTestDir(t)
			if err:=os.WriteFile(filepath.Join(dir,"sudo"),[]byte(tc.script),0700); err!=nil { t.Fatal(err) }
			name:="sudo-"+tc.name
			// Fake sudo is scoped only to the disposable test session. No real
			// authentication is invoked or bypassed.
			if _,err:=c.Create(name,CreateOptions{Guarded:true,ExpectHost:host,ExpectUser:user,Env:[]string{"PATH="+dir+":"+os.Getenv("PATH")}}); err!=nil { t.Fatal(err) }
			s,err:=c.ManagedContext(name)
			if err!=nil { t.Fatal(err) }
			waitManagedPrompt(t,c,name,s)
			s,err=c.BindContext(name,5)
			if err!=nil { t.Fatal(err) }
			token:=s.Token
			if _,err:=c.EnterContext(name,"sudo","",true,tc.timeout); err==nil { t.Fatal("simulated sudo unexpectedly succeeded") }
			s,err=c.ManagedContext(name)
			if err!=nil || s.State!=tc.expected || s.Token!=token || s.Depth!=0 { t.Fatalf("after failure: %+v %v",s,err) }
			if tc.expected=="uncertain" {
				if _,err:=c.ShellExec(name,"true",5); err==nil { t.Fatal("uncertain exec accepted") }
				if _,err:=c.RecoverContext(name,token,5); err==nil { t.Fatal("authentication timeout recovered") }
			} else {
				r,err:=c.ShellExec(name,"printf parent",5)
				if err!=nil || r.Output!="parent" { t.Fatalf("parent not retained: %+v %v",r,err) }
			}
		})
	}
}

func TestSplitChildExitMarker(t *testing.T) {
	s:=&Server{}
	h:=&sessionHandle{state:StateRunning,managed:&managedContext{stack:[]ContextFrame{{Kind:"initial"},{Kind:"shell",enterID:"abc"}}}}
	s.observeManagedOutput(h,[]byte("noise\x1eab"))
	if h.agentPoisoned { t.Fatal("partial marker poisoned session") }
	s.observeManagedOutput(h,[]byte("c:E:0\x1f"))
	if !h.agentPoisoned || h.managed.uncertainReason!="child_exited" { t.Fatal("split marker not detected") }
}
