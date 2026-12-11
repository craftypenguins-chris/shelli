package daemon

import (
	"bytes"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFilesystemArmoredWriteFrames(t *testing.T) {
	id:=strings.Repeat("a",32)
	pin:=strings.Repeat("9",20)+":"+strings.Repeat("9",20)
	guard:=ShellGuard{Context:"cp-craftytools-dev.core.craftypenguins.ca|cp-chris|5015|12345678|12345678-1234-1234-1234-123456789012|pid:[4026531836]|mnt:[4026531832]"}
	r:=FSWriteRequest{Backend:FSBackendArmored,Path:[]byte("/tmp/"+strings.Repeat("\xff",253)+"/"+strings.Repeat("\xfe",253)),Data:rawFixture(MaxFSWriteBytes),ExpectedVersion:strings.Repeat("b",64),ExpectedSHA256:strings.Repeat("c",64)}
	if len(r.Path)!=512 || r.validate()!=nil { t.Fatal("invalid maximum byte path fixture") }
	prefix:=id+":1234:"+strconv.Itoa(len(r.Path))+":"
	for name,producer:=range map[string]string{
		"stage":fsWriteProducer(fsWriteStage,fsWriteArgs(r,id,"-","-","replace")...),
		"append":fsWriteProducer(fsWriteAppendSource(true),fsWriteArgs(r,id,pin,pin,base64.StdEncoding.EncodeToString(r.Data),"0")...),
		"replace":fsWriteProducer(fsWriteCommitSource(false),fsWriteArgs(r,id,pin,pin,fsWriteHash(r.Data),"4096","replace",prefix,r.ExpectedVersion,r.ExpectedSHA256)...),
		"create":fsWriteProducer(fsWriteCommitSource(true),fsWriteArgs(r,id,pin,pin,fsWriteHash(r.Data),"4096","create",prefix,"","")...),
		"cleanup":fsWriteProducer(fsWriteCleanup,fsWriteArgs(r,id,pin,pin)...),
	} {
		wire,err:=filesystemArmoredWire(id,producer,30,guard)
		if err!=nil || len(wire)>3500 || strings.Count(wire,"\n")!=1 { t.Fatalf("%s: %v",name,err) }
		t.Logf("%s: %d-byte producer, %d-byte bootstrap",name,len(producer),len(wire))
		if name=="append" && len(producer)<=3500 { t.Fatal("fixture does not exercise former command limit") }
	}
}

func setupArmoredWriteFixture(t *testing.T)(*Client,*ManagedStatus,func()) {
	t.Helper()
	if runtime.GOOS!="linux" { t.Skip("Linux staged filesystem") }
	host,user:=managedIdentity(t)
	policy:=defaultOperationPolicy()
	policy.AllowFilesystemWrites=true
	cfg:=DaemonConfiguration{Settings:DaemonSettings{Policy:policy,AuditMaxBytes:16*1024*1024}}
	c,cleanup:=setupTestServer(t,WithDaemonConfiguration(cfg,BuildIdentity{}))
	t.Cleanup(cleanup)
	st:=createManaged(t,c,"armored-write",host,user,"")
	waitManagedPrompt(t,c,"armored-write",st)
	st,err:=c.BindContext("armored-write",5)
	if err!=nil { t.Fatal(err) }
	grant:=func(){
		t.Helper()
		if _,err:=c.FilesystemWriteGrant("armored-write",st.InstanceID,st.Generation,st.Token,300,false); err!=nil { t.Fatal(err) }
	}
	return c,st,grant
}

func TestFilesystemArmoredWriteLongPath(t *testing.T) {
	c,st,grant:=setupArmoredWriteFixture(t)
	dir:=privateTestDir(t)
	parent:=filepath.Join(dir,strings.Repeat("\xff",180),strings.Repeat("\xfe",180))
	if err:=os.MkdirAll(parent,0700); err!=nil { t.Fatal(err) }
	n:=512-len(parent)-1
	if n<1 || n>255 { t.Fatal("invalid long path fixture") }
	p:=filepath.Join(parent,strings.Repeat("\xfd",n))
	data:=rawFixture(MaxFSWriteBytes)
	req:=FSWriteRequest{Backend:FSBackendArmored,Path:[]byte(p),Data:data,Create:true}
	guard:=ShellGuard{Context:st.Token}
	call:=func(r FSWriteRequest)(FSWriteResult,error){ return c.FilesystemWrite("armored-write",r,20,guard,st.InstanceID,st.Generation) }
	if _,err:=call(req); err==nil || !strings.Contains(err.Error(),"filesystem_write_grant_required") { t.Fatalf("ungranted write: %v",err) }
	grant()
	if _,err:=c.MachineProbe("armored-write",0,5,guard); err!=nil { t.Fatal(err) }
	before,_,err:=c.Read("armored-write","all",0,0)
	if err!=nil { t.Fatal(err) }
	out,err:=call(req)
	if err!=nil || out.Backend!=FSBackendArmored || !out.Created || out.Size!=len(data) { t.Fatalf("long path create: %+v %v",out,err) }
	if got,err:=os.ReadFile(p); err!=nil || !bytes.Equal(got,data) { t.Fatal("created bytes mismatch") }
	meta,err:=c.Filesystem("armored-write",FSRequest{Backend:FSBackendArmored,Operation:"stat",Path:req.Path},10,guard)
	if err!=nil || meta.Metadata==nil { t.Fatalf("stat: %v",err) }
	req.Create=false
	req.ExpectedVersion=meta.Metadata.Version
	req.ExpectedSHA256=fsWriteHash(data)
	req.Data=[]byte("replacement\x00\xff")
	out,err=call(req)
	if err!=nil || out.Created || out.Backend!=FSBackendArmored { t.Fatalf("replace: %+v %v",out,err) }
	if got,err:=os.ReadFile(p); err!=nil || !bytes.Equal(got,req.Data) { t.Fatal("replacement bytes mismatch") }
	if _,err:=call(req); err==nil || !strings.Contains(err.Error(),"CONFLICT") { t.Fatalf("stale replacement: %v",err) }
	entries,err:=os.ReadDir(parent)
	if err!=nil || len(entries)!=1 { t.Fatal("unexpected staging artifacts") }
	after,_,err:=c.Read("armored-write","all",0,0)
	if err!=nil || before!=after { t.Fatal("armored write leaked to history") }
}

func TestFilesystemArmoredWriteRevokedAfterStage(t *testing.T) {
	testFilesystemArmoredWriteRevoked(t,1)
}

func TestFilesystemArmoredWriteRevokedAfterAppend(t *testing.T) {
	testFilesystemArmoredWriteRevoked(t,2)
}

func testFilesystemArmoredWriteRevoked(t *testing.T,pauseAt int) {
	t.Helper()
	c,st,grant:=setupArmoredWriteFixture(t)
	dir:=privateTestDir(t)
	targetDir:=filepath.Join(dir,"target")
	if err:=os.Mkdir(targetDir,0700); err!=nil { t.Fatal(err) }
	realPython,err:=exec.LookPath("python3")
	if err!=nil { t.Fatal(err) }
	marker,release:=filepath.Join(dir,"checkpoint"),filepath.Join(dir,"release")
	counter:=filepath.Join(dir,"count")
	// Pause after the stage or append child, before its receipt. The outer
	// worker and capability probe are not intercepted. The test owns all
	// paths, processes and the disposable local session.
	script:="#!/bin/bash\nif [[ $1 == -c && $2 == 'import zlib,base64;exec('* ]]; then\n"+
		"  "+bashQuote(realPython)+" \"$@\"; rc=$?\n"+
		"  n=0; if [[ -f "+bashQuote(counter)+" ]]; then read -r n < "+bashQuote(counter)+"; fi\n"+
		"  n=$((n+1)); printf '%s\\n' \"$n\" > "+bashQuote(counter)+"\n"+
		"  if [[ $n == "+strconv.Itoa(pauseAt)+" ]]; then\n"+
		"    : > "+bashQuote(marker)+"\n"+
		"    while [[ ! -e "+bashQuote(release)+" ]]; do sleep 0.02; done\n"+
		"  fi\n  exit \"$rc\"\nfi\nexec "+bashQuote(realPython)+" \"$@\"\n"
	if err=os.WriteFile(filepath.Join(dir,"python3"),[]byte(script),0700); err!=nil { t.Fatal(err) }
	if _,err=c.ShellExec("armored-write","export PATH="+bashQuote(dir)+":\"$PATH\"",5); err!=nil { t.Fatal(err) }
	grant()
	defer os.WriteFile(release,nil,0600)
	req:=FSWriteRequest{Backend:FSBackendArmored,Path:[]byte(filepath.Join(targetDir,"file")),Data:rawFixture(MaxFSWriteBytes),Create:true}
	guard:=ShellGuard{Context:st.Token}
	done:=make(chan error,1)
	go func(){ _,e:=c.FilesystemWrite("armored-write",req,20,guard,st.InstanceID,st.Generation); done<-e }()
	deadline:=time.Now().Add(8*time.Second)
	for {
		if _,err=os.Stat(marker); err==nil { break }
		select { case e:=<-done: t.Fatalf("write ended before staged revocation: %v",e); default: }
		if time.Now().After(deadline) { t.Fatal("stage checkpoint unavailable") }
		time.Sleep(10*time.Millisecond)
	}
	entries,err:=os.ReadDir(targetDir)
	if err!=nil || len(entries)!=1 || !strings.HasPrefix(entries[0].Name(),".shelli-stage-") { t.Fatal("expected only pinned stage at checkpoint") }
	info,err:=entries[0].Info()
	wantSize:=int64(0)
	if pauseAt==2 { wantSize=int64(len(req.Data)) }
	if err!=nil || info.Size()!=wantSize { t.Fatal("unexpected stage size before revocation") }
	if _,err=c.FilesystemWriteGrant("armored-write",st.InstanceID,st.Generation,st.Token,0,true); err!=nil { t.Fatal(err) }
	if err=os.WriteFile(release,nil,0600); err!=nil { t.Fatal(err) }
	select {
	case e:=<-done:
		if e==nil || !strings.Contains(e.Error(),"WRITE_AUTHORIZATION_LOST") { t.Fatalf("revoked write: %v",e) }
	case <-time.After(25*time.Second): t.Fatal("revoked write did not finish")
	}
	entries,err=os.ReadDir(targetDir)
	if err!=nil || len(entries)!=0 { t.Fatal("revocation published destination or left stage") }
	out,err:=c.ShellExec("armored-write","printf healthy",5)
	if err!=nil || out.Output!="healthy" { t.Fatalf("context not restored after revocation: %v",err) }
}
