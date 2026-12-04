package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const DefaultFileHistoryBytes = 64*1024*1024

// Both storage backends use the same relative-cursor loss accounting.
func recordHistoryEviction(meta *SessionMeta,n int64) {
	meta.OutputDropped+=n
	meta.ReadDropped+=max(0,n-meta.ReadPos)
	meta.ReadPos=max(0,meta.ReadPos-n)
	for k,v:=range meta.Cursors {
		if lost:=max(0,n-v); lost>0 {
			if meta.CursorDropped==nil { meta.CursorDropped=make(map[string]int64) }
			meta.CursorDropped[k]+=lost
		}
		meta.Cursors[k]=max(0,v-n)
	}
}

type historyTrim struct {
	Meta SessionMeta `json:"meta"`
	Size int64 `json:"size"`
}

func (s *FileStorage) trimPaths(name string)(string,string){
	return filepath.Join(s.dataDir,name+".trim-out"),filepath.Join(s.dataDir,name+".trim-meta")
}

// Write a private replacement atomically. The containing private directory
// is trusted; never overwrite an unsafe existing inode.
func atomicHistoryFile(path string,data []byte) error {
	if f,err:=OpenPrivateFile(path,os.O_RDONLY); err==nil { f.Close() } else if !os.IsNotExist(err) { return err }
	dir:=filepath.Dir(path)
	f,err:=os.CreateTemp(dir,".history-")
	if err!=nil { return err }
	defer os.Remove(f.Name())
	if _,err=f.Write(data); err!=nil { f.Close(); return err }
	if err=f.Sync(); err!=nil { f.Close(); return err }
	if err=f.Close(); err!=nil { return err }
	if err=os.Rename(f.Name(),path); err!=nil { return err }
	return syncDirectory(dir)
}

// A durable journal is written only after staging a complete replacement.
// Rename consumes the staged file; its presence therefore identifies the
// pre-rename state. Reapplying the exact metadata snapshot is idempotent.
func (s *FileStorage) recoverTrimLocked(name string) error {
	stage,journal:=s.trimPaths(name)
	f,err:=OpenPrivateFile(journal,os.O_RDONLY)
	if os.IsNotExist(err) {
		if f,e:=OpenPrivateFile(stage,os.O_RDONLY); e==nil { f.Close(); return os.Remove(stage) } else if !os.IsNotExist(e) { return e }
		return nil
	}
	if err!=nil { return err }
	defer f.Close()
	var tx historyTrim
	d:=json.NewDecoder(f)
	if err=d.Decode(&tx); err!=nil || tx.Meta.Name!=name || tx.Size<0 || tx.Size>1024*1024*1024 { return fmt.Errorf("invalid history compaction journal") }
	if staged,e:=OpenPrivateFile(stage,os.O_RDONLY); e==nil {
		info,e:=staged.Stat()
		staged.Close()
		if e!=nil || info.Size()!=tx.Size { return fmt.Errorf("invalid staged history size") }
		if old,e:=OpenPrivateFile(s.outputPath(name),os.O_RDONLY); e!=nil { return e } else { old.Close() }
		if err=os.Rename(stage,s.outputPath(name)); err!=nil { return err }
		if err=syncDirectory(s.dataDir); err!=nil { return err }
	} else if !os.IsNotExist(e) { return e }
	out,err:=OpenPrivateFile(s.outputPath(name),os.O_RDONLY)
	if err!=nil { return err }
	info,err:=out.Stat()
	out.Close()
	if err!=nil || info.Size()!=tx.Size { return fmt.Errorf("compacted history size mismatch") }
	if err=s.saveMetaLocked(name,&tx.Meta); err!=nil { return err }
	if err=os.Remove(journal); err!=nil { return err }
	return syncDirectory(s.dataDir)
}

// Keep the newest 75% of the configured capacity on overflow to amortize
// compaction. Stream retained bytes; do not allocate a full history buffer.
func (s *FileStorage) compactLocked(name string,in *os.File,oldSize int64,data []byte) error {
	meta,err:=s.loadMetaLocked(name)
	if err!=nil { return err }
	keep:=max(int64(1),s.maxHistoryBytes*3/4)
	total:=oldSize+int64(len(data))
	drop:=total-keep
	if drop<=0 { return fmt.Errorf("invalid compaction boundary") }
	stage,journal:=s.trimPaths(name)
	f,err:=OpenPrivateFile(stage,os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err!=nil { return err }
	// Do not remove a staged file on failure after the journal may have
	// become durable. Recovery handles both pre- and post-journal states.
	if drop<oldSize {
		_,err=io.CopyN(f,io.NewSectionReader(in,drop,oldSize-drop),oldSize-drop)
	} else { data=data[drop-oldSize:] }
	if err==nil { _,err=f.Write(data) }
	if err==nil { err=f.Sync() }
	closeErr:=f.Close()
	if err==nil { err=closeErr }
	if err!=nil { return err }
	recordHistoryEviction(meta,drop)
	tx,err:=json.Marshal(historyTrim{Meta:*meta,Size:keep})
	if err!=nil { return err }
	if err=atomicHistoryFile(journal,tx); err!=nil { return err }
	return s.recoverTrimLocked(name)
}

// Called at construction before metadata is exposed to the server.
func (s *FileStorage) recoverHistory() error {
	entries,err:=os.ReadDir(s.dataDir)
	if err!=nil { return err }
	names:=map[string]bool{}
	for _,entry:=range entries {
		name:=entry.Name()
		for _,suffix:=range []string{".trim-out",".trim-meta",".out"} {
			if len(name)>len(suffix) && name[len(name)-len(suffix):]==suffix {
				n:=name[:len(name)-len(suffix)]
				if err:=ValidateSessionName(n); err!=nil { return err }
				names[n]=true
				break
			}
		}
	}
	for name:=range names {
		if err:=s.recoverTrimLocked(name); err!=nil { return fmt.Errorf("recover history %s: %w",name,err) }
		if s.maxHistoryBytes==0 { continue }
		f,err:=OpenPrivateFile(s.outputPath(name),os.O_RDONLY)
		if os.IsNotExist(err) { continue }
		if err!=nil { return err }
		info,err:=f.Stat()
		if err==nil && info.Size()>s.maxHistoryBytes { err=s.compactLocked(name,f,info.Size(),nil) }
		f.Close()
		if err!=nil { return err }
	}
	return nil
}
