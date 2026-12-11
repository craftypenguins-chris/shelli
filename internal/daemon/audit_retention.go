package daemon

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const defaultAuditMaxBytes int64 = 16*1024*1024

// Serialized under Server.mu. Rotation keeps one previous generation;
// replacement of that generation is intentional bounded retention.
// Never rotate via a user-supplied path or follow an unsafe previous file.
func (s *Server) appendAuditLocked(data []byte,durable bool) error {
	limit:=defaultAuditMaxBytes
	if s.configuration!=nil && s.configuration.Settings.AuditMaxBytes>0 { limit=s.configuration.Settings.AuditMaxBytes }
	if int64(len(data))>limit { return fmt.Errorf("audit event exceeds rotation limit") }
	info,err:=s.auditFile.Stat()
	if err!=nil { return err }
	if info.Size()>limit-int64(len(data)) {
		current:=filepath.Join(s.socketDir,"security-audit.jsonl")
		previous:=current+".1"
		if f,err:=OpenPrivateFile(previous,os.O_RDONLY); err==nil { f.Close() } else if !os.IsNotExist(err) { return err }
		if err=s.auditFile.Sync(); err!=nil { return err }
		if err=os.Rename(current,previous); err!=nil { return err }
		old:=s.auditFile
		s.auditFile=nil
		_ = old.Close()
		s.auditFile,err=s.openAudit()
		if err!=nil { return err }
		s.auditRotations++
		if err=syncDirectory(s.socketDir); err!=nil { return err }
	}
	n,err:=s.auditFile.Write(data)
	if err==nil && n!=len(data) { err=io.ErrShortWrite }
	if err==nil && durable { err=s.auditFile.Sync() }
	return err
}
