package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoppedArchiveStorage(t *testing.T) {
	for _,backend:=range []string{"memory","file"} {
		t.Run(backend,func(t *testing.T){
			dir:=privateTestDir(t)
			var storage OutputStorage=NewMemoryStorage(4096)
			if backend=="file" {
				var err error
				storage,err=NewFileStorage(filepath.Join(dir,"data"))
				if err!=nil { t.Fatal(err) }
			}
			now:=time.Now()
			meta:=&SessionMeta{Name:"archive-test",Managed:true,InstanceID:"old-instance",State:StateStopped,CreatedAt:now,StoppedAt:&now}
			if err:=storage.Create(meta.Name,meta); err!=nil { t.Fatal(err) }
			want:=[]byte{0,255,13,10,27,1}
			if err:=storage.Append(meta.Name,want); err!=nil { t.Fatal(err) }
			s,err:=NewServer(WithStorage(storage),WithSocketDir(dir))
			if err!=nil { t.Fatal(err) }
			h:=s.handles[meta.Name]
			h.agentBusy=true
			if _,err=s.archiveStoppedLocked(h); err==nil { t.Fatal("busy archive accepted") }
			h.agentBusy=false
			archive,err:=s.archiveStoppedLocked(h)
			if err!=nil { t.Fatal(err) }
			for name,mode:=range map[string]os.FileMode{"":0700,"session.out":0600,"session.meta":0600} {
				info,err:=os.Stat(filepath.Join(archive,name))
				if err!=nil || info.Mode().Perm()!=mode { t.Fatalf("archive permissions %s: %v %v",name,info,err) }
			}
			got,err:=os.ReadFile(filepath.Join(archive,"session.out"))
			if err!=nil || !bytes.Equal(got,want) { t.Fatal("archive binary content changed") }
			raw,err:=os.ReadFile(filepath.Join(archive,"session.meta"))
			if err!=nil { t.Fatal(err) }
			var saved SessionMeta
			if err=json.Unmarshal(raw,&saved); err!=nil || saved.InstanceID!=meta.InstanceID || saved.State!=StateStopped { t.Fatalf("archive metadata: %+v %v",saved,err) }
			if !storage.Exists(meta.Name) { t.Fatal("archive deleted original") }
		})
	}
}

func TestAbandonedStartupCleanupGate(t *testing.T) {
	dir:=privateTestDir(t)
	storage:=NewMemoryStorage(4096)
	s,err:=NewServer(WithStorage(storage),WithSocketDir(dir))
	if err!=nil { t.Fatal(err) }
	now:=time.Now()
	h:=&sessionHandle{name:"abandoned",state:StateRunning,agentPoisoned:true,managed:&managedContext{instance:"old",uncertainReason:"startup_readiness_timeout",readyDeadline:now}}
	if err:=storage.Create(h.name,&SessionMeta{Name:h.name,State:StateRunning,Managed:true}); err!=nil { t.Fatal(err) }
	s.handles[h.name]=h
	s.cleanupAbandonedStartupLocked(h,now.Add(abandonedStartupGrace-time.Millisecond))
	if h.state!=StateRunning { t.Fatal("stopped before grace") }
	h.agentBusy=true
	s.cleanupAbandonedStartupLocked(h,now.Add(abandonedStartupGrace))
	if h.state!=StateRunning { t.Fatal("stopped active lease") }
	h.agentBusy=false
	s.cleanupAbandonedStartupLocked(h,now.Add(abandonedStartupGrace))
	if h.state!=StateStopped || h.stopReason!="startup_timeout" { t.Fatalf("startup not stopped: %+v",h) }
	m,err:=storage.LoadMeta(h.name)
	if err!=nil || m.State!=StateStopped || m.StopReason!="startup_timeout" { t.Fatalf("metadata: %+v %v",m,err) }
}
