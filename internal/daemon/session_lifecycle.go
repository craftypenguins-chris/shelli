package daemon

import (
	"fmt"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"
	"syscall"
)

const abandonedStartupGrace = 10*time.Second

// Called with Server.mu. Signal the actual owned Process object, never a
// PID recovered from disk. captureOutput alone waits/reaps the launcher.
func (s *Server) requestLauncherStopLocked(h *sessionHandle) {
	if h.done!=nil { close(h.done); h.done=nil }
	if h.pty!=nil { h.pty.Close(); h.pty=nil }
	if h.cmd!=nil && !h.stopRequested {
		h.stopRequested=true
		proc:=h.cmd.Process
		_ = proc.Signal(syscall.SIGTERM)
		go func(){
			time.Sleep(KillGracePeriod)
			_ = proc.Kill()
		}()
	}
}

func (s *Server) stopSessionLocked(h *sessionHandle,reason string) error {
	s.requestLauncherStopLocked(h)
	h.state=StateStopped
	h.stopReason=reason
	now:=time.Now()
	h.stoppedAt=&now
	s.auditLocked(h,"session_stop",reason)
	return s.storage.UpdateMeta(h.name,func(meta *SessionMeta){
		meta.State=StateStopped
		meta.StoppedAt=&now
		meta.StopReason=reason
	})
}

// Only abandoned unbound startups are automatically stopped. A bound
// uncertain operation requires explicit operator review. Transport loss
// is handled separately by the PTY reader, even if Wait blocks.
func (s *Server) cleanupAbandonedStartupLocked(h *sessionHandle,now time.Time) {
	m:=h.managed
	if m==nil || h.state!=StateRunning || h.agentBusy || m.token!="" || m.uncertainReason!="startup_readiness_timeout" { return }
	if m.readyDeadline.IsZero() || now.Before(m.readyDeadline.Add(abandonedStartupGrace)) { return }
	_ = s.stopSessionLocked(h,"startup_timeout")
}

func syncDirectory(path string) error {
	f,err:=os.Open(path)
	if err!=nil { return err }
	defer f.Close()
	return f.Sync()
}

func copyArchiveFile(path string,src io.Reader) error {
	f,err:=OpenPrivateFile(path,os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err!=nil { return err }
	_,err=io.Copy(f,src)
	if err==nil { err=f.Sync() }
	closeErr:=f.Close()
	if err!=nil { return err }
	return closeErr
}

// Archive the exact retained history and metadata under the daemon's
// private runtime. Publish only a complete directory. No payload is
// returned in the create response. File-backed histories are streamed,
// not read into unbounded daemon memory.
func (s *Server) archiveStoppedLocked(h *sessionHandle) (string,error) {
	if h.state!=StateStopped || h.agentBusy || h.cmd!=nil || h.managed==nil { return "",fmt.Errorf("replacement requires a stopped, reaped guarded session") }
	root:=filepath.Join(s.socketDir,"archives")
	if err:=EnsurePrivateDir(root); err!=nil { return "",err }
	id,err:=newFrameID()
	if err!=nil { return "",err }
	tmp,err:=os.MkdirTemp(root,".pending-")
	if err!=nil { return "",err }
	defer os.RemoveAll(tmp)
	if fs,ok:=s.storage.(*FileStorage); ok {
		fs.mu.RLock()
		err=func()error{
			for _,pair:=range [][2]string{{fs.metaPath(h.name),"session.meta"},{fs.outputPath(h.name),"session.out"}} {
				f,e:=OpenPrivateFile(pair[0],os.O_RDONLY)
				if e!=nil { return e }
				e=copyArchiveFile(filepath.Join(tmp,pair[1]),f)
				f.Close()
				if e!=nil { return e }
			}
			return nil
		}()
		fs.mu.RUnlock()
	} else {
		err=archiveMemorySnapshot(s.storage,h.name,tmp)
	}
	if err!=nil { return "",err }
	if err=syncDirectory(tmp); err!=nil { return "",err }
	final:=filepath.Join(root,id)
	if err=os.Rename(tmp,final); err!=nil { return "",err }
	if err=syncDirectory(root); err!=nil { return "",err }
	return final,nil
}

func archiveMemorySnapshot(storage OutputStorage,name,dir string) error {
	meta,err:=storage.LoadMeta(name)
	if err!=nil { return err }
	data,err:=json.MarshalIndent(meta,"","  ")
	if err!=nil { return err }
	if err=copyArchiveFile(filepath.Join(dir,"session.meta"),bytes.NewReader(data)); err!=nil { return err }
	output,err:=storage.ReadAll(name)
	if err!=nil { return err }
	return copyArchiveFile(filepath.Join(dir,"session.out"),bytes.NewReader(output))
}
