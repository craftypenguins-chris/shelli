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
	"syscall"
	"testing"
)

func TestFilesystemWriteRequestValidation(t *testing.T) {
	digest:=strings.Repeat("a",64)
	for _,r:=range []FSWriteRequest{
		{Path:[]byte("relative"),Create:true},
		{Path:[]byte("/tmp/.shelli-stage-test"),Create:true},
		{Path:[]byte("/tmp/file"),Create:true,ExpectedVersion:digest},
		{Path:[]byte("/tmp/file"),ExpectedVersion:digest},
		{Path:[]byte("/tmp/file"),Create:true,Data:make([]byte,4097)},
	} {
		if err:=r.validate(); err==nil { t.Fatalf("invalid write accepted: %+v",r) }
	}
	if err:=(FSWriteRequest{Path:[]byte("/tmp/file"),ExpectedVersion:digest,ExpectedSHA256:digest}).validate(); err!=nil { t.Fatal(err) }
}

func TestFilesystemWriteFrames(t *testing.T) {
	id:=strings.Repeat("a",32)
	pin:=strings.Repeat("9",20)+":"+strings.Repeat("9",20)
	guard:=ShellGuard{Context:"cp-craftytools-dev.core.craftypenguins.ca|cp-chris|5015|12345678|12345678-1234-1234-1234-123456789012|pid:[4026531836]|mnt:[4026531832]"}
	for _,path:=range []string{"/tmp/shelli-write.ABCDEFGH/file","/tmp/"+strings.Repeat("x",96)} {
		r:=FSWriteRequest{Path:[]byte(path),ExpectedVersion:strings.Repeat("b",64),ExpectedSHA256:strings.Repeat("c",64)}
		prefix:=id+":1234:"+strconv.Itoa(len(r.Path))+":"
		for name,producer:=range map[string]string{
			"stage":fsWriteProducer(fsWriteStage,fsWriteArgs(r,id,"-","-","replace")...),
			"append":fsWriteProducer(fsWriteAppend,fsWriteArgs(r,id,pin,pin,base64.StdEncoding.EncodeToString(make([]byte,fsWriteChunk)),"4096")...),
			"replace":fsWriteProducer(fsWriteCommitSource(false),fsWriteArgs(r,id,pin,pin,strings.Repeat("d",64),"4096","replace",prefix,r.ExpectedVersion,r.ExpectedSHA256)...),
			"create":fsWriteProducer(fsWriteCommitSource(true),fsWriteArgs(r,id,pin,pin,strings.Repeat("d",64),"4096","create",prefix,"","")...),
			"cleanup":fsWriteProducer(fsWriteCleanup,fsWriteArgs(r,id,pin,pin)...),
		} {
			wire:=guardedShellFrame(id,machineCommand(id,producer),guard)
			t.Logf("%s path bytes %d: physical frame %d bytes",name,len(path),len(wire))
			if len(wire)>3500 || strings.Count(wire,"\n")!=1 { t.Fatalf("%s physical frame length %d",name,len(wire)) }
		}
	}
}

func TestFilesystemWriteLiteralWord(t *testing.T) {
	for _,arg:=range []string{"","YWJjZA==","-","12:34","a_b-c/+","a b","a'\"b","$(printf nope)","*","~","$HOME","a\nb","\xff"} {
		cmd:=exec.Command("bash","--noprofile","--norc","-c","builtin printf '%s' "+fsWriteWord(arg))
		b,err:=cmd.Output()
		if err!=nil || string(b)!=arg { t.Fatalf("literal word %q: %q %v",arg,b,err) }
	}
}

// Exercise the actual daemon-generated remote helper locally, including
// non-UTF8 filenames. Full CLI integration separately tests leases/RPC.
func TestFilesystemWriteHelper(t *testing.T) {
	if runtime.GOOS!="linux" { t.Skip("Linux write backend") }
	if _,err:=exec.LookPath("python3"); err!=nil { t.Fatal("Python 3 required for write helper regression") }
	dir:=privateTestDir(t)
	p:=filepath.Join(dir,"weird ' ; \n\xff")
	r:=FSWriteRequest{Path:[]byte(p),Create:true,Data:make([]byte,4096)}
	for i:=range r.Data { r.Data[i]=byte(i) }
	id:=strings.Repeat("a",32)
	run:=func(src string,pp,sp string,extra ...string)string{
		t.Helper()
		producer:=fsWriteProducer(src,fsWriteArgs(r,id,pp,sp,extra...)...)
		cmd:=exec.Command("bash","--noprofile","--norc","-c","export LC_ALL=C; "+producer)
		b,err:=cmd.CombinedOutput()
		if err!=nil { t.Fatalf("fixture helper failed: %v %q",err,b) }
		return string(b)
	}
	stage:=func(mode string)(string,string){
		t.Helper()
		v:=run(fsWriteStage,"-","-",mode)
		pins:=fsStageIdentity.FindStringSubmatch(v)
		if len(pins)!=3 { t.Fatalf("invalid stage fixture response: %q",v) }
		return pins[1],pins[2]
	}
	appendData:=func(pp,sp string){
		t.Helper()
		for off:=0;off<len(r.Data);{
			end:=min(off+fsWriteChunk,len(r.Data))
			if v:=run(fsWriteAppend,pp,sp,base64.StdEncoding.EncodeToString(r.Data[off:end]),strconv.Itoa(off)); v!="OK" { t.Fatal(v) }
			off=end
		}
	}
	prefix:=strings.Repeat("b",32)+":1:"+strconv.Itoa(len(r.Path))+":"
	commit:=func(pp,sp,mode,version,oldhash string)string{
		return run(fsWriteCommitSource(mode=="create"),pp,sp,fsWriteHash(r.Data),strconv.Itoa(len(r.Data)),mode,prefix,version,oldhash)
	}
	pp,sp:=stage("create")
	appendData(pp,sp)
	if _,err:=os.Stat(p); !os.IsNotExist(err) { t.Fatal("destination published before commit") }
	if v:=commit(pp,sp,"create","",""); v!="OK:"+fsWriteHash(r.Data) { t.Fatal(v) }
	b,err:=os.ReadFile(p)
	if err!=nil || !bytes.Equal(b,r.Data) { t.Fatal("create content mismatch") }
	if v:=run(fsWriteStage,"-","-","create"); v!="ERR:CONFLICT" { t.Fatal(v) }
	// Derive the same stat version as the read API in the same environment.
	statCmd:="stat"; if _,err:=os.Stat("/usr/bin/gnustat"); err==nil { statCmd="/usr/bin/gnustat" }
	cmd:=exec.Command(statCmd,"--printf",fsStatFormat,"--",p)
	cmd.Env=append(os.Environ(),"LC_ALL=C")
	raw,err:=cmd.Output()
	if err!=nil { t.Fatal(err) }
	version:=fsVersion(raw,FSResult{InstanceID:strings.Repeat("b",32),ContextGeneration:1,Path:r.Path})
	oldhash:=fsWriteHash(r.Data)
	r.Data=[]byte("replacement\x00\xff")
	pp,sp=stage("replace"); appendData(pp,sp)
	if v:=commit(pp,sp,"replace",version,strings.Repeat("0",64)); v!="ERR:CONFLICT" { t.Fatal(v) }
	if v:=run(fsWriteCleanup,pp,sp); v!="OK" { t.Fatal(v) }
	if b,err:=os.ReadFile(p); err!=nil || fsWriteHash(b)!=oldhash { t.Fatal("conflict changed destination") }
	pp,sp=stage("replace"); appendData(pp,sp)
	if v:=commit(pp,sp,"replace",version,oldhash); v!="OK:"+fsWriteHash(r.Data) { t.Fatal(v) }
	if b,err:=os.ReadFile(p); err!=nil || !bytes.Equal(b,r.Data) { t.Fatal("replacement mismatch") }
	if err:=os.Chmod(p,0640); err!=nil { t.Fatal(err) }
	info,err:=os.Stat(p)
	if err!=nil { t.Fatal(err) }
	statAgain:=exec.Command(statCmd,"--printf",fsStatFormat,"--",p)
	statAgain.Env=append(os.Environ(),"LC_ALL=C")
	raw,err=statAgain.Output()
	if err!=nil { t.Fatal(err) }
	version=fsVersion(raw,FSResult{InstanceID:strings.Repeat("b",32),ContextGeneration:1,Path:r.Path})
	oldhash=fsWriteHash(r.Data)
	kept:=[]byte("kept")
	r.Data=kept
	pp,sp=stage("replace"); appendData(pp,sp)
	if v:=commit(pp,sp,"replace",version,strings.Repeat("0",64)); v!="ERR:CONFLICT" { t.Fatal(v) }
	if v:=run(fsWriteCleanup,pp,sp); v!="OK" { t.Fatal(v) }
	if b,err=os.ReadFile(p); err!=nil || !bytes.Equal(b,[]byte("replacement\x00\xff")) { t.Fatal("stale write changed destination") }
	st,err:=os.Stat(p)
	if err!=nil || st.Mode().Perm()!=0640 || st.Sys().(*syscall.Stat_t).Uid!=info.Sys().(*syscall.Stat_t).Uid || st.Sys().(*syscall.Stat_t).Gid!=info.Sys().(*syscall.Stat_t).Gid { t.Fatal("stale write changed metadata") }
	pp,sp=stage("replace"); appendData(pp,sp)
	if v:=commit(pp,sp,"replace",version,oldhash); !strings.HasPrefix(v,"OK:") { t.Fatal(v) }
	st,err=os.Stat(p)
	if err!=nil || st.Mode().Perm()!=0640 || st.Sys().(*syscall.Stat_t).Uid!=info.Sys().(*syscall.Stat_t).Uid || st.Sys().(*syscall.Stat_t).Gid!=info.Sys().(*syscall.Stat_t).Gid { t.Fatal("replacement dropped owner or mode") }
	if b,err=os.ReadFile(p); err!=nil || !bytes.Equal(b,kept) { t.Fatal("replacement content mismatch") }
	entries,err:=os.ReadDir(dir)
	if err!=nil || len(entries)!=1 { t.Fatal("unexpected leftover staging files") }
}
