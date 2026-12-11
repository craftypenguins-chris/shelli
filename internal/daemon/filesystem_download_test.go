package daemon

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFilesystemDownloadManifest(t *testing.T) {
	id:=strings.Repeat("a",32)
	req:=FSRequest{Backend:FSBackendArmored,Operation:"stat",Path:[]byte("/tmp/"+strings.Repeat("\xff",253)+"/"+strings.Repeat("\xfe",253)),ExpectedInstance:id,ExpectedGeneration:1234,ExpectedVersion:strings.Repeat("b",64)}
	manifest,parts,err:=filesystemDownloadManifest(req,MaxFSInlineFile)
	if err!=nil { t.Fatal(err) }
	if len(parts)!=19 || parts[len(parts)-1].Operation!="checksum" { t.Fatal("invalid download plan") }
	z,err:=zlib.NewReader(bytes.NewReader(manifest))
	if err!=nil { t.Fatal(err) }
	raw,err:=io.ReadAll(z)
	z.Close()
	if err!=nil { t.Fatal(err) }
	var producers []string
	if err=json.Unmarshal(raw,&producers); err!=nil || len(producers)!=len(parts) { t.Fatal("invalid manifest") }
	offset:=0
	for i,part:=range parts {
		want,e:=fsProducer(part)
		if e!=nil || producers[i]!=want || part.ExpectedVersion!=req.ExpectedVersion { t.Fatal("producer or version mismatch") }
		if part.Operation=="read" {
			if part.Offset!=int64(offset) || part.Length!=min(MaxFSRead,MaxFSInlineFile-offset) { t.Fatal("incorrect download range") }
			offset+=part.Length
		}
	}
	if offset!=MaxFSInlineFile { t.Fatal("incomplete range plan") }
	guard:=ShellGuard{Context:"cp-craftytools-dev.core.craftypenguins.ca|cp-chris|5015|12345678|12345678-1234-1234-1234-123456789012|pid:[4026531836]|mnt:[4026531832]"}
	wire,err:=filesystemManifestWire(filesystemDownloadHelper,id,manifest,120,guard)
	if err!=nil { t.Fatal(err) }
	t.Logf("persistent download: %d-byte manifest, %d-byte bootstrap",len(manifest),len(wire))
	if len(wire)>3500 || strings.Count(wire,"\n")!=1 { t.Fatal("invalid bootstrap") }
	if _,_,err=filesystemDownloadManifest(req,MaxFSInlineFile+1); err==nil { t.Fatal("oversized download accepted") }
	req.ExpectedVersion=""
	if _,_,err=filesystemDownloadManifest(req,0); err==nil { t.Fatal("unpinned download accepted") }
}

func TestFilesystemPersistentDownload(t *testing.T) {
	if runtime.GOOS!="linux" { t.Skip("Linux GNU filesystem") }
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	const session="persistent-download"
	st:=createManaged(t,c,session,host,user,"")
	waitManagedPrompt(t,c,session,st)
	st,err:=c.BindContext(session,5)
	if err!=nil { t.Fatal(err) }
	guard:=ShellGuard{Context:st.Token}
	dir:=privateTestDir(t)
	realPython,err:=exec.LookPath("python3")
	if err!=nil { t.Fatal(err) }
	log:=filepath.Join(dir,"launches")
	script:="#!/bin/bash\nif [[ $1 == -I && $2 == -S && $3 == -u ]]; then printf 'helper\\n' >> "+bashQuote(log)+"; fi\nexec "+bashQuote(realPython)+" \"$@\"\n"
	if err=os.WriteFile(filepath.Join(dir,"python3"),[]byte(script),0700); err!=nil { t.Fatal(err) }
	if _,err=c.ShellExec(session,"export PATH="+bashQuote(dir)+":\"$PATH\"",5); err!=nil { t.Fatal(err) }
	if _,err=c.MachineProbe(session,0,5,guard); err!=nil { t.Fatal(err) }
	before,_,err:=c.Read(session,"all",0,0)
	if err!=nil { t.Fatal(err) }
	for _,size:=range []int{0,MaxFSInlineFile} {
		p:=filepath.Join(dir,"file-\xff")
		data:=rawFixture(size)
		if err=os.WriteFile(p,data,0600); err!=nil { t.Fatal(err) }
		req:=FSRequest{Backend:FSBackendInline,Operation:"stat",Path:[]byte(p)}
		meta,e:=c.Filesystem(session,req,10,guard)
		if e!=nil { t.Fatal(e) }
		req.Backend=FSBackendArmored
		req.ExpectedInstance=meta.InstanceID
		req.ExpectedGeneration=meta.ContextGeneration
		req.ExpectedVersion=meta.Metadata.Version
		var buf bytes.Buffer
		got,e:=c.FilesystemDownload(session,req,size,120,guard,&buf)
		if e!=nil || len(got.Data)!=0 || !bytes.Equal(buf.Bytes(),data) || got.SHA256!=fsWriteHash(data) || got.Metadata==nil || *got.Metadata!=*meta.Metadata { t.Fatalf("download %d: %v",size,e) }
		if size>MaxFSRead && (got.MaxChunk==0 || got.MaxChunk>MaxFSRead) { t.Fatalf("download %d arrived as one message (%d)",size,got.MaxChunk) }
	}
	b,err:=os.ReadFile(log)
	if err!=nil || string(b)!="helper\nhelper\n" { t.Fatalf("expected one helper per download, got %q: %v",b,err) }
	after,_,err:=c.Read(session,"all",0,0)
	if err!=nil || before!=after { t.Fatal("download leaked to history") }
	out,err:=c.ShellExec(session,"printf healthy",5)
	if err!=nil || out.Output!="healthy" { t.Fatalf("shell return: %v",err) }
}

func TestFilesystemDownloadConflict(t *testing.T) {
	if runtime.GOOS!="linux" { t.Skip("Linux GNU filesystem") }
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	const session="download-conflict"
	st:=createManaged(t,c,session,host,user,"")
	waitManagedPrompt(t,c,session,st)
	st,err:=c.BindContext(session,5)
	if err!=nil { t.Fatal(err) }
	guard:=ShellGuard{Context:st.Token}
	dir:=privateTestDir(t)
	p:=filepath.Join(dir,"file")
	data:=rawFixture(MaxFSRead+17)
	if err=os.WriteFile(p,data,0600); err!=nil { t.Fatal(err) }
	realBash,err:=exec.LookPath("bash")
	if err!=nil { t.Fatal(err) }
	marker:=filepath.Join(dir,"changed")
	// Only the first download range child is intercepted. Change the
	// disposable fixture AFTER it emits its stable metadata and bytes.
	script:="#!/bin/bash\n"+bashQuote(realBash)+" \"$@\"; rc=$?\n"+
		"if [[ $rc == 0 && $1 == --noprofile && $4 == *'iflag=skip_bytes'* && ! -e "+bashQuote(marker)+" ]]; then\n"+
		"  : > "+bashQuote(marker)+"; printf changed > "+bashQuote(p)+"\nfi\nexit \"$rc\"\n"
	if err=os.WriteFile(filepath.Join(dir,"bash"),[]byte(script),0700); err!=nil { t.Fatal(err) }
	if _,err=c.ShellExec(session,"export PATH="+bashQuote(dir)+":\"$PATH\"",5); err!=nil { t.Fatal(err) }
	req:=FSRequest{Backend:FSBackendInline,Operation:"stat",Path:[]byte(p)}
	meta,err:=c.Filesystem(session,req,10,guard)
	if err!=nil { t.Fatal(err) }
	req.Backend=FSBackendArmored
	req.ExpectedInstance=meta.InstanceID
	req.ExpectedGeneration=meta.ContextGeneration
	req.ExpectedVersion=meta.Metadata.Version
	before,_,err:=c.Read(session,"all",0,0)
	if err!=nil { t.Fatal(err) }
	if got,e:=c.FilesystemDownload(session,req,len(data),30,guard,io.Discard); e==nil || !strings.Contains(e.Error(),"CONFLICT") || len(got.Data)!=0 { t.Fatalf("changing download accepted: %v",e) }
	if _,err=os.Stat(marker); err!=nil { t.Fatal("mutation checkpoint not reached") }
	after,_,err:=c.Read(session,"all",0,0)
	if err!=nil || before!=after { t.Fatal("failed download leaked to history") }
	out,err:=c.ShellExec(session,"printf healthy",5)
	if err!=nil || out.Output!="healthy" { t.Fatalf("known conflict did not restore context: %v",err) }
}
