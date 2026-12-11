package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmptyArmoredManifestKeepsHashList(t *testing.T) {
	id:=strings.Repeat("a",32)
	r:=FSWriteRequest{Path:[]byte("/tmp/empty"),Create:true,Size:0,ContentSHA256:fsWriteHash(nil),ChunkSHA256:[]string{}}
	manifest,err:=filesystemWriteManifest(r,id,"p","create",r.ContentSHA256)
	if err!=nil { t.Fatal(err) }
	if !bytes.Contains(manifest,[]byte(`"H":[]`)) { t.Fatalf("empty hash list was omitted: %s",manifest) }
}

func TestFilesystemTransactionBootstrap(t *testing.T) {
	id:=strings.Repeat("a",32)
	guard:=ShellGuard{Context:"cp-craftytools-dev.core.craftypenguins.ca|cp-chris|5015|12345678|12345678-1234-1234-1234-123456789012|pid:[4026531836]|mnt:[4026531832]"}
	r:=FSWriteRequest{Backend:FSBackendArmored,Path:[]byte("/tmp/"+strings.Repeat("\xff",253)+"/"+strings.Repeat("\xfe",253)),Data:rawFixture(MaxFSArmoredWriteBytes),ExpectedVersion:strings.Repeat("b",64),ExpectedSHA256:strings.Repeat("c",64)}
	manifest,err:=filesystemWriteManifest(r,id,id+":1234:512:","replace",fsWriteHash(r.Data))
	if err!=nil { t.Fatal(err) }
	wire,err:=filesystemTransactionWire(id,manifest,30,guard)
	if err!=nil { t.Fatal(err) }
	t.Logf("persistent transaction: %d-byte manifest, %d-byte bootstrap",len(manifest),len(wire))
	if len(wire)>3500 || strings.Count(wire,"\n")!=1 || len(manifest)<=3500 { t.Fatal("unexpected manifest or physical frame size") }
	var plan map[string][]string
	if err=json.Unmarshal(manifest,&plan); err!=nil || len(plan)!=5 { t.Fatal("invalid manifest") }
	if len(plan["H"])!=32 || plan["W"][7]!="" { t.Fatal("manifest embeds data or missing chunk digests") }
	for i,d:=range plan["H"] { if d!=fsWriteHash(r.Data[i*fsArmoredWriteChunk:(i+1)*fsArmoredWriteChunk]) { t.Fatal("manifest chunk digest mismatch") } }
	for _,op:=range []string{"S","W","C","D"} {
		argv:=plan[op]
		if len(argv)<7 || argv[0]!="python3" || argv[1]!="-c" || argv[4]!=id || argv[5]!="-" || argv[6]!="-" { t.Fatalf("invalid %s argv",op) }
	}
}

func transactionFixtureCapture(id string,manifest []byte)*rawProbeCapture {
	c:=newFilesystemTransactionCapture(id,manifest)
	c.feed([]byte("\x1e"+id+":B\x1f"))
	c.feed(streamPacket(id,'R',0,nil))
	d:=sha256.Sum256(manifest)
	c.feed(streamPacket(id,'H',1,d[:]))
	return c
}

func TestFilesystemTransactionReceipts(t *testing.T) {
	id:=strings.Repeat("a",32)
	manifest:=[]byte("synthetic manifest")
	c:=transactionFixtureCapture(id,manifest)
	digest:=sha256.New()
	digest.Write(manifest)
	for i,reply:=range [][]byte{[]byte("OK:1:2:3:4"),[]byte("OK"),[]byte("OK:"+strings.Repeat("a",64))} {
		seq:=i+2
		if err:=c.armTransactionResponse('F',seq,nil); err!=nil { t.Fatal(err) }
		p:=streamPacket(id,'F',seq,reply)
		for _,b:=range p {
			if tail:=c.feed([]byte{b}); len(tail)!=0 { t.Fatal("receipt leaked") }
		}
		if c.err!=nil || c.count!=seq+1 || !bytes.Equal(c.echo,reply) { t.Fatalf("receipt %d: %v",seq,c.err) }
		d:=sha256.Sum256(reply)
		digest.Write(d[:])
	}
	d:=digest.Sum(nil)
	if err:=c.armTransactionResponse('A',5,d); err!=nil { t.Fatal(err) }
	end:=[]byte("\x1e"+id+":E:0\x1f")
	tail:=c.feed(append(streamPacket(id,'A',5,d),end...))
	if c.err!=nil || !c.finish.done || !bytes.Equal(tail,end) || c.count!=c.finalCount() { t.Fatal("close not verified") }
}

func TestFilesystemTransactionRejectsUnexpectedReceipts(t *testing.T) {
	id:=strings.Repeat("a",32)
	for _,kind:=range []string{"idle","wrong-sequence","oversize","trailing","digest","premature-close"} {
		t.Run(kind,func(t *testing.T){
			c:=transactionFixtureCapture(id,[]byte("manifest"))
			if kind=="idle" {
				c.feed(streamPacket(id,'F',2,[]byte("OK")))
			} else {
				if err:=c.armTransactionResponse('F',2,nil); err!=nil { t.Fatal(err) }
				p:=streamPacket(id,'F',2,[]byte("OK"))
				switch kind {
				case "wrong-sequence": p=streamPacket(id,'F',3,[]byte("OK"))
				case "oversize": p=streamPacket(id,'F',2,make([]byte,1025))
				case "trailing": p=append(p,'x')
				case "digest": p[53]^=1
				case "premature-close": p=streamPacket(id,'A',2,nil)
				}
				c.feed(p)
			}
			if c.err==nil { t.Fatal("unexpected receipt accepted") }
			if err:=c.armTransactionResponse('F',2,nil); err==nil { t.Fatal("corruption recovered") }
		})
	}
	c:=transactionFixtureCapture(id,[]byte("manifest"))
	if err:=c.armTransactionResponse('F',2,nil); err!=nil { t.Fatal(err) }
	if err:=c.armTransactionResponse('A',3,make([]byte,32)); err==nil { t.Fatal("close during pending response accepted") }
}

func TestFilesystemTransactionSingleHelper(t *testing.T) {
	c,st,grant:=setupArmoredWriteFixture(t)
	dir:=privateTestDir(t)
	realPython,err:=exec.LookPath("python3")
	if err!=nil { t.Fatal(err) }
	log:=filepath.Join(dir,"launches")
	script:="#!/bin/bash\n"+
		"if [[ $1 == -I && $2 == -S && $3 == -u ]]; then printf 'helper\\n' >> "+bashQuote(log)+"; fi\n"+
		"if [[ $1 == -c && $2 == 'import zlib,base64;exec('* ]]; then printf 'child %s\\n' \"$PPID\" >> "+bashQuote(log)+"; fi\n"+
		"exec "+bashQuote(realPython)+" \"$@\"\n"
	if err=os.WriteFile(filepath.Join(dir,"python3"),[]byte(script),0700); err!=nil { t.Fatal(err) }
	if _,err=c.ShellExec("armored-write","export PATH="+bashQuote(dir)+":\"$PATH\"",5); err!=nil { t.Fatal(err) }
	grant()
	path:=filepath.Join(dir,"target")
	req:=FSWriteRequest{Backend:FSBackendArmored,Path:[]byte(path),Data:rawFixture(MaxFSWriteBytes),Create:true}
	out,err:=c.FilesystemWrite("armored-write",req,20,ShellGuard{Context:st.Token},st.InstanceID,st.Generation)
	if err!=nil || !out.Created || out.Size!=len(req.Data) { t.Fatalf("write receipt: %+v %v",out,err) }
	b,err:=os.ReadFile(log)
	if err!=nil { t.Fatal(err) }
	lines:=strings.Split(strings.TrimSpace(string(b)),"\n")
	if len(lines)!=4 || lines[0]!="helper" || !strings.HasPrefix(lines[1],"child ") || lines[1]!=lines[2] || lines[1]!=lines[3] { t.Fatalf("expected one worker with three children, got %q",b) }
	if got,err:=os.ReadFile(path); err!=nil || !bytes.Equal(got,req.Data) { t.Fatal("published data mismatch") }
}


func TestFilesystemBulkWrite(t *testing.T) {
	c,st,grant:=setupArmoredWriteFixture(t)
	dir:=privateTestDir(t)
	guard:=ShellGuard{Context:st.Token}
	grant()
	data:=rawFixture(MaxFSArmoredWriteBytes)
	// Distinguish the chunks so that reordering and replay cannot pass.
	for i:=0;i<len(data);i+=fsArmoredWriteChunk { data[i]=byte(i/fsArmoredWriteChunk) }
	req:=FSWriteRequest{Backend:FSBackendArmored,Path:[]byte(filepath.Join(dir,"bulk")),Data:data,Create:true}
	if err:=req.validate(); err!=nil { t.Fatal(err) }
	tooLarge:=req
	tooLarge.Data=make([]byte,MaxFSArmoredWriteBytes+1)
	if tooLarge.validate()==nil { t.Fatal("oversized armored write accepted") }
	inline:=req
	inline.Backend=FSBackendInline
	if inline.validate()==nil { t.Fatal("oversized inline write accepted") }
	if _,err:=c.MachineProbe("armored-write",0,5,guard); err!=nil { t.Fatal(err) }
	before,_,err:=c.Read("armored-write","all",0,0)
	if err!=nil { t.Fatal(err) }
	out,err:=c.FilesystemWrite("armored-write",req,120,guard,st.InstanceID,st.Generation)
	if err!=nil || !out.Created || out.Size!=len(data) || out.SHA256!=fsWriteHash(data) || out.MaxChunk==0 || out.MaxChunk>fsArmoredWriteChunk { t.Fatalf("bulk create: %+v %v",out,err) }
	if got,err:=os.ReadFile(string(req.Path)); err!=nil || !bytes.Equal(got,data) { t.Fatal("bulk data mismatch") }
	meta,err:=c.Filesystem("armored-write",FSRequest{Backend:FSBackendArmored,Operation:"stat",Path:req.Path},10,guard)
	if err!=nil || meta.Metadata==nil { t.Fatalf("bulk stat: %v",err) }
	req.Create=false
	req.ExpectedVersion=meta.Metadata.Version
	req.ExpectedSHA256=fsWriteHash(data)
	req.Data=rawFixture(fsArmoredWriteChunk+17)
	out,err=c.FilesystemWrite("armored-write",req,120,guard,st.InstanceID,st.Generation)
	if err!=nil || out.Created || out.Size!=len(req.Data) { t.Fatalf("bulk replace: %+v %v",out,err) }
	if got,err:=os.ReadFile(string(req.Path)); err!=nil || !bytes.Equal(got,req.Data) { t.Fatal("bulk replacement mismatch") }
	entries,err:=os.ReadDir(dir)
	if err!=nil || len(entries)!=1 { t.Fatal("staging artifacts remain") }
	after,_,err:=c.Read("armored-write","all",0,0)
	if err!=nil || before!=after { t.Fatal("bulk data leaked to terminal history") }
}
