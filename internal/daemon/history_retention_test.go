package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBoundedFileHistoryCursorLoss(t *testing.T) {
	dir:=privateTestDir(t)
	s,err:=NewBoundedFileStorage(dir,16)
	if err!=nil { t.Fatal(err) }
	name:="bounded"
	if err=s.Create(name,&SessionMeta{Name:name,State:StateStopped}); err!=nil { t.Fatal(err) }
	if err=s.Append(name,[]byte("0123456789")); err!=nil { t.Fatal(err) }
	if _,err=s.ReadNew(name,"fast"); err!=nil { t.Fatal(err) }
	if err=s.UpdateMeta(name,func(m *SessionMeta){ advanceCursor(m,"slow",4) }); err!=nil { t.Fatal(err) }
	if err=s.Append(name,[]byte("abcdefghij")); err!=nil { t.Fatal(err) }
	got,err:=s.ReadAll(name)
	if err!=nil || string(got)!="89abcdefghij" { t.Fatalf("retained %q: %v",got,err) }
	s,err=NewBoundedFileStorage(dir,16)
	if err!=nil { t.Fatal(err) }
	for _,tc:=range []struct{cursor,want string; lost int64}{
		{"fast","abcdefghij",0},
		{"slow","89abcdefghij",4},
		{"new","89abcdefghij",8},
	} {
		chunk,err:=s.ReadNew(name,tc.cursor)
		if err!=nil || string(chunk.Data)!=tc.want || chunk.DroppedBytes!=tc.lost || chunk.Position!=12 { t.Fatalf("%s: %+v %v",tc.cursor,chunk,err) }
		again,err:=s.ReadNew(name,tc.cursor)
		if err!=nil || len(again.Data)!=0 || again.DroppedBytes!=0 { t.Fatalf("repeat cursor: %+v %v",again,err) }
	}
	if err=s.Append(name,bytes.Repeat([]byte("x"),40)); err!=nil { t.Fatal(err) }
	got,err=s.ReadAll(name)
	if err!=nil || !bytes.Equal(got,bytes.Repeat([]byte("x"),12)) { t.Fatalf("oversize append: %q %v",got,err) }
	m,err:=s.LoadMeta(name)
	if err!=nil || m.OutputDropped!=48 { t.Fatalf("metadata: %+v %v",m,err) }
}

func TestHistoryCompactionRecovery(t *testing.T) {
	for _,phase:=range []string{"staged_only","journal_written","output_renamed","meta_committed"} {
		t.Run(phase,func(t *testing.T){
			dir:=privateTestDir(t)
			s,err:=NewBoundedFileStorage(dir,16)
			if err!=nil { t.Fatal(err) }
			name:="recovery"
			meta:=&SessionMeta{Name:name,State:StateStopped,ReadPos:2}
			if err=s.Create(name,meta); err!=nil { t.Fatal(err) }
			if err=s.Append(name,[]byte("0123456789")); err!=nil { t.Fatal(err) }
			stage,journal:=s.trimPaths(name)
			if err=writePrivateFile(stage,[]byte("89abcdefghij")); err!=nil { t.Fatal(err) }
			if phase!="staged_only" {
				recordHistoryEviction(meta,8)
				tx,err:=json.Marshal(historyTrim{Meta:*meta,Size:12})
				if err!=nil { t.Fatal(err) }
				if err=atomicHistoryFile(journal,tx); err!=nil { t.Fatal(err) }
			}
			if phase=="output_renamed" || phase=="meta_committed" {
				if err=os.Rename(stage,s.outputPath(name)); err!=nil { t.Fatal(err) }
			}
			if phase=="meta_committed" {
				if err=s.SaveMeta(name,meta); err!=nil { t.Fatal(err) }
			}
			for i:=0;i<2;i++ {
				s,err=NewBoundedFileStorage(dir,16)
				if err!=nil { t.Fatal(err) }
				out,err:=s.ReadAll(name)
				if err!=nil { t.Fatal(err) }
				m,err:=s.LoadMeta(name)
				if err!=nil { t.Fatal(err) }
				if phase=="staged_only" {
					if string(out)!="0123456789" || m.OutputDropped!=0 || m.ReadPos!=2 { t.Fatalf("uncommitted stage changed history: %q %+v",out,m) }
				} else if string(out)!="89abcdefghij" || m.OutputDropped!=8 || m.ReadDropped!=6 || m.ReadPos!=0 { t.Fatalf("recovery: %q %+v",out,m) }
				for _,p:=range []string{stage,journal} {
					if _,err=os.Stat(p); !os.IsNotExist(err) { t.Fatalf("transaction residue: %s %v",p,err) }
				}
			}
		})
	}
}

func TestArchiveAdmissionDoesNotDeleteExisting(t *testing.T) {
	dir:=privateTestDir(t)
	storage:=NewMemoryStorage(4096)
	now:=time.Now()
	meta:=&SessionMeta{Name:"archived",Managed:true,InstanceID:"old",State:StateStopped,CreatedAt:now,StoppedAt:&now}
	if err:=storage.Create(meta.Name,meta); err!=nil { t.Fatal(err) }
	if err:=storage.Append(meta.Name,[]byte("fixture")); err!=nil { t.Fatal(err) }
	cfg:=DaemonConfiguration{Settings:DaemonSettings{ArchiveMaxBytes:4096,ArchiveMaxCount:1}}
	s,err:=NewServer(WithStorage(storage),WithSocketDir(dir),WithDaemonConfiguration(cfg,BuildIdentity{}))
	if err!=nil { t.Fatal(err) }
	h:=s.handles[meta.Name]
	first,err:=s.archiveStoppedLocked(h)
	if err!=nil { t.Fatal(err) }
	if _,err=s.archiveStoppedLocked(h); err==nil { t.Fatal("archive count limit ignored") }
	data,err:=os.ReadFile(filepath.Join(first,"session.out"))
	if err!=nil || string(data)!="fixture" || !storage.Exists(meta.Name) { t.Fatal("archive refusal changed existing history") }
}
