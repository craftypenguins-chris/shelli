package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileValidation(t *testing.T) {
	p:=ConnectionProfile{Transport:"teleport",Target:"dev-node",ExpectedHost:"dev.example.org",ExpectedUser:"tester",ReadyTimeout:40,ExecutionTimeout:17,Privilege:ProfilePrivilege{TTL:"2m",IdleTimeout:"30s"}}
	d,command,err:=p.Resolve("dev")
	if err!=nil || command!="tsh ssh --no-relogin --request-mode=off -tt dev-node @SHELLI_BASH@" || d.ExecutionTimeout!=17 || d.PrivilegeTTLSeconds!=120 || d.PrivilegeIdleSeconds!=30 { t.Fatalf("profile: %+v %q %v",d,command,err) }
	for _,target:=range []string{"-oProxyCommand=bad","node;true","node $(id)","node\nother","node/other","node'"} {
		bad:=p
		bad.Target=target
		if _,_,err:=bad.Resolve("dev"); err==nil { t.Fatalf("invalid target accepted: %q",target) }
	}
	p.Transport="ssh"
	if _,command,err=p.Resolve("dev"); err!=nil || !strings.Contains(command,"BatchMode=yes -o StrictHostKeyChecking=yes -tt -- dev-node") { t.Fatalf("SSH resolver: %q %v",command,err) }
	p.Transport="local"; p.Target=""
	d,command,err=p.Resolve("dev")
	if err!=nil || command!="@SHELLI_BASH@" { t.Fatalf("local resolver: %q %v",command,err) }
	p.Privilege.TTL="1ms"
	if _,_,err=p.Resolve("dev"); err==nil { t.Fatal("fractional second accepted") }
	p.Privilege.TTL="2m"
	no:=false
	p.Guarded=&no
	if _,_,err=p.Resolve("dev"); err==nil { t.Fatal("unguarded profile accepted") }
}

func TestProfileConfigPrivacyAndStrictness(t *testing.T) {
	dir:=privateTestDir(t)
	path:=filepath.Join(dir,"profiles.json")
	valid:="{\"profiles\":{\"dev\":{\"transport\":\"local\",\"expected_host\":\"host\",\"expected_user\":\"user\"}}}"
	for _,bad:=range []string{
		"null",
		"{\"profiles\":null}",
		valid+" {}",
		strings.Replace(valid,"\"transport\":\"local\"","\"transport\":\"local\",\"Transport\":\"local\"",1),
		strings.Replace(valid,"\"transport\":\"local\"","\"transport\":\"local\",\"password\":\"fixture\"",1),
		strings.Repeat(" ",maxProfileFile+1),
	} {
		if err:=os.WriteFile(path,[]byte(bad),0600); err!=nil { t.Fatal(err) }
		if _,err:=LoadProfiles(path); err==nil { t.Fatal("invalid profile file accepted") }
	}
	if err:=os.WriteFile(path,[]byte(valid),0600); err!=nil { t.Fatal(err) }
	cfg,err:=LoadProfiles(path)
	if err!=nil || len(cfg.Profiles)!=1 { t.Fatalf("valid config: %v",err) }
	if err=os.Chmod(path,0644); err!=nil { t.Fatal(err) }
	if _,err=LoadProfiles(path); err==nil { t.Fatal("public config accepted") }
	if err=os.Chmod(path,0600); err!=nil { t.Fatal(err) }
	link:=filepath.Join(dir,"alias.json")
	if err=os.Symlink(path,link); err!=nil { t.Fatal(err) }
	if _,err=LoadProfiles(link); err==nil { t.Fatal("symlink accepted") }
}

func TestProfileSessionDefaults(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	p:=ConnectionProfile{Transport:"local",ExpectedHost:host,ExpectedUser:user,ReadyTimeout:20,ExecutionTimeout:17,Privilege:ProfilePrivilege{TTL:"2m",IdleTimeout:"30s"}}
	opts:=CreateOptions{Guarded:true,ProfileName:"fixture",Profile:&p}
	if _,err:=c.Create("profile-a",opts); err!=nil { t.Fatal(err) }
	if _,err:=c.Create("profile-b",opts); err!=nil { t.Fatal(err) }
	p.ExecutionTimeout=99
	a,err:=c.WaitReady(context.Background(),"profile-a",10,true)
	if err!=nil || a.Profile==nil || a.Profile.ExecutionTimeout!=17 { t.Fatalf("profile a: %+v %v",a,err) }
	b,err:=c.WaitReady(context.Background(),"profile-b",10,true)
	if err!=nil || b.InstanceID==a.InstanceID || b.Token==a.Token || b.Profile.ExecutionTimeout!=17 { t.Fatalf("profile b: %+v %v",b,err) }
	for _,timeout:=range []int{0,23} {
		task,err:=c.StartTask("profile-a","printf fixture",timeout,ShellGuard{})
		want:=timeout
		if want==0 { want=17 }
		if err!=nil || task.TimeoutSec!=want { t.Fatalf("task deadline: %+v %v",task,err) }
		if st:=waitTaskState(t,c,task.ID); st.State!="completed" { t.Fatalf("task: %+v",st) }
	}
	r,err:=c.ShellExec("profile-b","printf healthy",0)
	if err!=nil || r.Output!="healthy" { t.Fatalf("default sync execution: %+v %v",r,err) }
	opts.Command="unexpected"
	if _,err=c.Create("bad-profile",opts); err==nil { t.Fatal("conflicting command accepted") }
}
