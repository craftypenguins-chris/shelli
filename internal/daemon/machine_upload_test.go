package daemon

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestUploadProbeRounds(t *testing.T) {
	for _,n:=range []int{0,1,768,769,4096} {
		data:=make([]byte,n)
		for i:=range data { data[i]=byte(i) }
		rounds,err:=uploadRounds(data)
		if err!=nil || len(rounds)!=max(1,(n+MaxUploadChunk-1)/MaxUploadChunk) { t.Fatalf("size %d: %v",n,err) }
		var joined []byte
		seen:=map[string]bool{}
		for _,r:=range rounds {
			if !r.verifyUpload || len(r.expected)>MaxUploadChunk || seen[r.id] || !taskIDPattern.MatchString(r.id) { t.Fatal("invalid upload round") }
			seen[r.id]=true
			joined=append(joined,r.expected...)
		}
		if !bytes.Equal(joined,data) { t.Fatal("chunk mismatch") }
	}
	if _,err:=uploadRounds(make([]byte,MaxUploadProbe+1)); err==nil { t.Fatal("oversize accepted") }
}

func TestManagedUploadProbe(t *testing.T) {
	host,user:=managedIdentity(t)
	c,cleanup:=setupTestServer(t)
	defer cleanup()
	name:="upload-probe"
	st:=createManaged(t,c,name,host,user,"")
	if _,err:=c.UploadProbe(name,[]byte{1},5,ShellGuard{},"",0); err==nil { t.Fatal("unbound upload accepted") }
	waitManagedPrompt(t,c,name,st)
	st,err:=c.BindContext(name,5)
	if err!=nil { t.Fatal(err) }
	guard:=ShellGuard{Context:st.Token}
	if _,err=c.MachineProbe(name,0,5,guard); err!=nil { t.Fatal(err) }
	before,_,err:=c.Read(name,"all",0,0)
	if err!=nil { t.Fatal(err) }
	for _,n:=range []int{0,1,769,MaxUploadProbe} {
		data:=make([]byte,n)
		for i:=range data { data[i]=byte(i) }
		r,err:=c.UploadProbe(name,data,10,guard,st.InstanceID,st.Generation)
		if err!=nil || !bytes.Equal(r.Data,data) { t.Fatalf("upload size %d: %v",n,err) }
	}
	if _,err=c.UploadProbe(name,[]byte{1},5,guard,st.InstanceID,st.Generation+1); err==nil || !strings.Contains(err.Error(),"CONTEXT_MISMATCH") { t.Fatalf("stale generation: %v",err) }
	if _,err=c.FilesystemWriteGrant(name,st.InstanceID,st.Generation,st.Token,300,false); err==nil { t.Fatal("default write grant allowed") }
	after,_,err:=c.Read(name,"all",0,0)
	if err!=nil || before!=after { t.Fatal("private upload traffic leaked") }
	out,err:=c.ShellExec(name,"printf healthy",5)
	if err!=nil || out.Output!="healthy" { t.Fatalf("execution after upload: %v",err) }
}

func TestFilesystemGrantInvalidation(t *testing.T) {
	now:=time.Now()
	m:=&managedContext{generation:2,writeGrantGeneration:2,writeGrantUntil:now.Add(time.Minute),token:"fixture"}
	h:=&sessionHandle{managed:m,state:StateRunning}
	if !filesystemGrantActive(h,now) { t.Fatal("valid grant denied") }
	if filesystemGrantActive(h,now.Add(time.Minute)) { t.Fatal("expired grant accepted") }
	m.generation++
	if filesystemGrantActive(h,now) { t.Fatal("stale grant accepted") }
	m.generation--
	h.agentPoisoned=true
	if filesystemGrantActive(h,now) { t.Fatal("uncertain grant accepted") }
	h.agentPoisoned=false
	h.transportLost=true
	if filesystemGrantActive(h,now) { t.Fatal("lost transport grant accepted") }
	h.transportLost=false
	m.stack=[]ContextFrame{{ExpiresAt:now.Add(-time.Second)}}
	if filesystemGrantActive(h,now) { t.Fatal("expired privilege grant accepted") }
}
