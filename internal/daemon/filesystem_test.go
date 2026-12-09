package daemon

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"strings"
	"testing"
)

func TestFilesystemRequestValidation(t *testing.T) {
	for _,p:=range []string{"","relative","/tmp/../etc/passwd","/tmp//x","/tmp/x/","/tmp/\x00x","/proc/self/status","/sys/kernel","/dev/null","/"+strings.Repeat("x",512)} {
		if _,err:=fsProducer(FSRequest{Operation:"stat",Path:[]byte(p)}); err==nil { t.Fatalf("invalid path accepted: %q",p) }
	}
	for _,r:=range []FSRequest{
		{Operation:"write",Path:[]byte("/tmp/file")},
		{Operation:"read",Path:[]byte("/tmp/file"),Offset:-1},
		{Operation:"read",Path:[]byte("/tmp/file"),Length:MaxFSRead+1},
		{Operation:"stat",Path:[]byte("/tmp/file"),ExpectedGeneration:1},
	} {
		if _,err:=fsProducer(r); err==nil { t.Fatalf("invalid request accepted: %+v",r) }
	}
}

func TestFilesystemManagedRead(t *testing.T) {
	for _,backend:=range []string{FSBackendInline,FSBackendArmored} {
		t.Run(backend,func(t *testing.T){ testFilesystemManagedRead(t,backend) })
	}
}

func testFilesystemManagedRead(t *testing.T,backend string) {
	if runtime.GOOS!="linux" { t.Skip("GNU/Linux filesystem backend") }
	dir:=privateTestDir(t)
	var longPath string
	if backend==FSBackendArmored {
		longDir:=filepath.Join(dir,strings.Repeat("\xff",180),strings.Repeat("\xfe",180))
		if err:=os.MkdirAll(longDir,0700); err!=nil { t.Fatal(err) }
		n:=512-len(longDir)-1
		if n<1 || n>255 { t.Fatal("invalid long path fixture") }
		longPath=filepath.Join(longDir,strings.Repeat("\xfd",n))
		if len(longPath)!=512 { t.Fatal("long path fixture length") }
		if err:=os.WriteFile(longPath,[]byte("long path fixture"),0600); err!=nil { t.Fatal(err) }
	}
	name:=filepath.Join(dir,"weird ' ; $(printf nope)\n\xff")
	want:=make([]byte,MaxFSRead+1024)
	for i:=range want { want[i]=byte(i) }
	if err:=os.WriteFile(name,want,0600); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(filepath.Join(dir,"empty"),nil,0600); err!=nil { t.Fatal(err) }
	if err:=os.Symlink(name,filepath.Join(dir,"link")); err!=nil { t.Fatal(err) }
	if err:=os.Symlink(dir,filepath.Join(dir,"alias")); err!=nil { t.Fatal(err) }
	if err:=syscall.Mkfifo(filepath.Join(dir,"fifo"),0600); err!=nil { t.Fatal(err) }
	large:=filepath.Join(dir,"large")
	if err:=os.WriteFile(large,nil,0600); err!=nil { t.Fatal(err) }
	if err:=os.Truncate(large,MaxFSInlineFile+1); err!=nil { t.Fatal(err) }
	denied:=filepath.Join(dir,"denied")
	if err:=os.WriteFile(denied,[]byte("private"),0000); err!=nil { t.Fatal(err) }
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	session:="fs-fixture"
	initial:=createManaged(t,c,session,host,user,"")
	waitManagedPrompt(t,c,session,initial)
	if _,err:=c.Filesystem(session,FSRequest{Backend:backend,Operation:"capabilities"},5,ShellGuard{}); err==nil { t.Fatal("unbound filesystem accepted") }
	initial,err:=c.BindContext(session,5)
	if err!=nil { t.Fatal(err) }
	guard:=ShellGuard{Context:initial.Token}
	call:=func(r FSRequest)(FSResult,error){ r.Backend=backend; return c.Filesystem(session,r,10,guard) }
	if _,err=call(FSRequest{Operation:"capabilities"}); err!=nil { t.Fatal(err) }
	before,_,err:=c.Read(session,"all",0,0)
	if err!=nil { t.Fatal(err) }
	meta,err:=call(FSRequest{Operation:"stat",Path:[]byte(name)})
	if err!=nil || meta.Metadata==nil || meta.Metadata.Size!=int64(len(want)) || meta.Metadata.Mode!=0600 || meta.Metadata.Type!="file" || meta.Backend!=backend { t.Fatalf("stat: %+v %v",meta.Metadata,err) }
	if backend==FSBackendArmored {
		long,e:=call(FSRequest{Operation:"read",Path:[]byte(longPath),Length:64})
		if e!=nil || !bytes.Equal(long.Data,[]byte("long path fixture")) || !long.EOF { t.Fatalf("512-byte path: %v",e) }
		inline,e:=c.Filesystem(session,FSRequest{Backend:FSBackendInline,Operation:"stat",Path:[]byte(name)},10,guard)
		if e!=nil || inline.Metadata==nil || *inline.Metadata!=*meta.Metadata { t.Fatalf("cross-backend metadata mismatch: %v",e) }
	}
	req:=FSRequest{Operation:"read",Path:[]byte(name),Length:MaxFSRead,ExpectedVersion:meta.Metadata.Version,ExpectedInstance:meta.InstanceID,ExpectedGeneration:meta.ContextGeneration}
	first,err:=call(req)
	if err!=nil || first.EOF || !bytes.Equal(first.Data,want[:MaxFSRead]) {
		// Only on failure: inspect the same GNU pipeline in the bound
		// disposable fixture. Discard file bytes; stderr may name ONLY
		// this synthetic test path. No production FS RPC exposes stderr.
		diagnostic:="( export LC_ALL=C; set -o pipefail; "+fsTools+"builtin printf 'Selected dd: %s\\n' \"$D\"; command \"$D\" --version | command head -n 1; p="+bashQuote(name)+"; x=$(command \"$D\" if=\"$p\" iflag=skip_bytes,count_bytes,fullblock,nofollow,nonblock skip=0 count=61440 status=none | command base64 -w0; builtin printf '.%s.%s' \"${PIPESTATUS[@]}\"); v=${x##*.}; x=${x%.*}; u=${x##*.}; x=${x%.*}; builtin printf '\\nPIPESTATUS: %s %s; encoded length: %s\\n' \"$u\" \"$v\" \"${#x}\" )"
		out,diagErr:=c.ShellExec(session,diagnostic,5)
		if out!=nil { t.Logf("synthetic fixture read diagnostic: %q (exit %d)",out.Output,out.ExitCode) }
		if diagErr!=nil { t.Logf("fixture diagnostic unavailable: %v",diagErr) }
		t.Fatalf("first range: %v (EOF=%t, bytes=%d)",err,first.EOF,len(first.Data))
	}
	req.Offset=MaxFSRead
	last,err:=call(req)
	if err!=nil || !last.EOF || !bytes.Equal(last.Data,want[MaxFSRead:]) { t.Fatalf("last range: %v",err) }
	req.Offset=int64(len(want)+1)
	eof,err:=call(req)
	if err!=nil || !eof.EOF || len(eof.Data)!=0 { t.Fatalf("EOF: %v",err) }
	req.Operation="checksum"; req.Offset=0; req.Length=0
	hash,err:=call(req)
	if err!=nil || hash.SHA256!=fmt.Sprintf("%x",sha256.Sum256(want)) { t.Fatalf("checksum: %v",err) }
	list,err:=call(FSRequest{Operation:"ls",Path:[]byte(dir)})
	if err!=nil { t.Fatal(err) }
	found:=false
	for _,entry:=range list.Entries { if string(entry.Name)==filepath.Base(name) && entry.Type=="file" { found=true } }
	if !found { t.Fatal("byte filename not preserved") }
	empty,err:=call(FSRequest{Operation:"read",Path:[]byte(filepath.Join(dir,"empty")),Length:10})
	if err!=nil || !empty.EOF || len(empty.Data)!=0 { t.Fatalf("empty: %v",err) }
	link,err:=call(FSRequest{Operation:"stat",Path:[]byte(filepath.Join(dir,"link"))})
	if err!=nil || link.Metadata.Type!="symlink" { t.Fatalf("lstat: %v",err) }
	if _,err=call(FSRequest{Operation:"read",Path:[]byte(filepath.Join(dir,"link")),Length:10}); err==nil { t.Fatal("symlink followed") }
	for _,p:=range []string{filepath.Join(dir,"alias","empty"),filepath.Join(dir,"fifo"),large,filepath.Join(dir,"missing")} {
		if _,err=call(FSRequest{Operation:"read",Path:[]byte(p),Length:10}); err==nil { t.Fatalf("unsafe read accepted: %q",p) }
	}
	if os.Geteuid()!=0 { if _,err=call(FSRequest{Operation:"read",Path:[]byte(denied),Length:10}); err==nil { t.Fatal("permission denied file read") } }
	req.ExpectedGeneration++
	if _,err=call(req); err==nil || !strings.Contains(err.Error(),"CONTEXT_MISMATCH") { t.Fatalf("generation mismatch: %v",err) }
	req.ExpectedGeneration--
	if err=os.WriteFile(name,[]byte("changed"),0600); err!=nil { t.Fatal(err) }
	if _,err=call(req); err==nil || !strings.Contains(err.Error(),"CONFLICT") { t.Fatalf("version conflict: %v",err) }
	after,_,err:=c.Read(session,"all",0,0)
	if err!=nil || before!=after { t.Fatal("filesystem exchange leaked to ordinary history") }
	out,err:=c.ShellExec(session,"printf healthy",5)
	if err!=nil || out.Output!="healthy" { t.Fatalf("ordinary execution: %v",err) }
}
