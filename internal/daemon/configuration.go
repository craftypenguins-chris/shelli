package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"
)

const maxDaemonConfig = 64*1024

// DaemonSettings is the resolved startup snapshot. Zero TTL disables
// expiration. OutputBytes is a memory backend limit, not a file quota.
type DaemonSettings struct {
	Policy OperationPolicy `json:"policy"`
	AuditMaxBytes int64 `json:"audit_max_bytes"`
	AuditRequired bool `json:"audit_required"`
	FileHistoryBytes int64 `json:"file_history_bytes"`
	ArchiveMaxBytes int64 `json:"archive_max_bytes"`
	ArchiveMaxCount int `json:"archive_max_count"`
	Backend string `json:"backend"`
	DataDir string `json:"data_dir"`
	MaxOutputBytes int `json:"max_output_bytes"`
	StoppedTTLSeconds int `json:"stopped_ttl_seconds"`
	LogFile string `json:"log_file,omitempty"`
}

type DaemonConfiguration struct {
	Path string `json:"path"`
	Present bool `json:"present"`
	Settings DaemonSettings `json:"settings"`
}

type daemonConfigFile struct {
	Policy *OperationPolicy `json:"policy,omitempty"`
	AuditMaxBytes *int64 `json:"audit_max_bytes,omitempty"`
	AuditRequired *bool `json:"audit_required,omitempty"`
	FileHistoryBytes *int64 `json:"file_history_bytes,omitempty"`
	ArchiveMaxBytes *int64 `json:"archive_max_bytes,omitempty"`
	ArchiveMaxCount *int `json:"archive_max_count,omitempty"`
	Backend *string `json:"backend,omitempty"`
	DataDir *string `json:"data_dir,omitempty"`
	MaxOutputBytes *int `json:"max_output_bytes,omitempty"`
	StoppedTTL *string `json:"stopped_ttl,omitempty"`
	LogFile *string `json:"log_file,omitempty"`
}

func (s DaemonSettings) Validate() error {
	if err:=s.Policy.Validate(); err!=nil { return err }
	if s.AuditMaxBytes<4096 || s.AuditMaxBytes>1024*1024*1024 { return fmt.Errorf("audit_max_bytes must be 4096–1073741824") }
	if s.FileHistoryBytes<4096 || s.FileHistoryBytes>1024*1024*1024 || s.ArchiveMaxBytes<4096 || s.ArchiveMaxBytes>1<<40 || s.ArchiveMaxCount<1 || s.ArchiveMaxCount>10000 { return fmt.Errorf("invalid history or archive limits") }
	if s.Backend!="file" && s.Backend!="memory" { return fmt.Errorf("backend must be file or memory") }
	if s.MaxOutputBytes<1 || s.MaxOutputBytes>1024*1024*1024 { return fmt.Errorf("max_output_bytes must be 1–1073741824") }
	if s.StoppedTTLSeconds<0 || s.StoppedTTLSeconds>365*86400 { return fmt.Errorf("stopped TTL must be between zero and 365 days") }
	if strings.ContainsAny(s.DataDir+s.LogFile,"\x00\r\n") || !filepath.IsAbs(s.DataDir) || (s.LogFile!="" && !filepath.IsAbs(s.LogFile)) { return fmt.Errorf("daemon data and log paths must be absolute") }
	return nil
}

func LoadDaemonConfiguration() (DaemonConfiguration,error) {
	runtimeDir,err:=RuntimeDir()
	if err!=nil { return DaemonConfiguration{},err }
	cfg:=DaemonConfiguration{Settings:DaemonSettings{Backend:"file",DataDir:filepath.Join(runtimeDir,"data"),MaxOutputBytes:DefaultMaxOutputSize,FileHistoryBytes:DefaultFileHistoryBytes,ArchiveMaxBytes:1<<30,ArchiveMaxCount:128,Policy:defaultOperationPolicy(),AuditMaxBytes:16*1024*1024}}
	path:=os.Getenv("SHELLI_DAEMON_CONFIG")
	explicit:=path!=""
	if !explicit {
		dir,err:=os.UserConfigDir()
		if err!=nil { return cfg,err }
		path=filepath.Join(dir,"shelli","daemon.json")
	}
	cfg.Path,err=filepath.Abs(path)
	if err!=nil { return cfg,err }
	f,err:=OpenPrivateFile(cfg.Path,os.O_RDONLY)
	if err!=nil {
		if os.IsNotExist(err) && !explicit { return cfg,cfg.Settings.Validate() }
		return cfg,err
	}
	defer f.Close()
	cfg.Present=true
	data,err:=io.ReadAll(io.LimitReader(f,maxDaemonConfig+1))
	if err!=nil { return cfg,err }
	if len(data)>maxDaemonConfig { return cfg,fmt.Errorf("daemon configuration exceeds 64 KiB") }
	tokens:=json.NewDecoder(bytes.NewReader(data))
	if err=checkProfileJSON(tokens,0); err!=nil { return cfg,fmt.Errorf("invalid daemon configuration JSON") }
	if _,err=tokens.Token(); err!=io.EOF { return cfg,fmt.Errorf("unexpected trailing daemon configuration JSON") }
	d:=json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	defaults:=defaultOperationPolicy()
	raw:=&daemonConfigFile{Policy:&defaults}
	if err=d.Decode(&raw); err!=nil || raw==nil { return cfg,fmt.Errorf("invalid daemon configuration schema") }
	if raw.Policy!=nil { cfg.Settings.Policy=*raw.Policy } else { return cfg,fmt.Errorf("policy cannot be null") }
	if raw.AuditMaxBytes!=nil { cfg.Settings.AuditMaxBytes=*raw.AuditMaxBytes }
	if raw.AuditRequired!=nil { cfg.Settings.AuditRequired=*raw.AuditRequired }
	if raw.FileHistoryBytes!=nil { cfg.Settings.FileHistoryBytes=*raw.FileHistoryBytes }
	if raw.ArchiveMaxBytes!=nil { cfg.Settings.ArchiveMaxBytes=*raw.ArchiveMaxBytes }
	if raw.ArchiveMaxCount!=nil { cfg.Settings.ArchiveMaxCount=*raw.ArchiveMaxCount }
	if raw.Backend!=nil { cfg.Settings.Backend=*raw.Backend }
	if raw.DataDir!=nil { cfg.Settings.DataDir=*raw.DataDir }
	if raw.MaxOutputBytes!=nil { cfg.Settings.MaxOutputBytes=*raw.MaxOutputBytes }
	if raw.LogFile!=nil { cfg.Settings.LogFile=*raw.LogFile }
	if raw.StoppedTTL!=nil {
		ttl,err:=ParseStoppedTTL(*raw.StoppedTTL)
		if err!=nil { return cfg,err }
		cfg.Settings.StoppedTTLSeconds=ttl
	}
	return cfg,cfg.Settings.Validate()
}

func ParseStoppedTTL(value string) (int,error) {
	d,err:=time.ParseDuration(value)
	if err!=nil || d<0 || d>365*24*time.Hour || d%time.Second!=0 { return 0,fmt.Errorf("stopped TTL must be whole seconds between zero and 365 days") }
	return int(d/time.Second),nil
}

type BuildIdentity struct {
	Version string `json:"version"`
	Commit string `json:"commit"`
	Date string `json:"date"`
	GoVersion string `json:"go_version"`
	Platform string `json:"platform"`
	SHA256 string `json:"sha256,omitempty"`
	VCSModified bool `json:"vcs_modified,omitempty"`
}

// The Linux proc link refers to the running executable inode, even when
// the binary on disk has been replaced. Hashing is done once per startup
// or explicit diagnostic invocation, never per RPC.
func CurrentBuild(version,commit,date string) BuildIdentity {
	b:=BuildIdentity{Version:version,Commit:commit,Date:date,GoVersion:runtime.Version(),Platform:runtime.GOOS+"/"+runtime.GOARCH}
	if info,ok:=debug.ReadBuildInfo(); ok {
		for _,v:=range info.Settings {
			if v.Key=="vcs.revision" && (b.Commit=="none" || b.Commit=="") { b.Commit=v.Value }
			if v.Key=="vcs.time" && (b.Date=="unknown" || b.Date=="") { b.Date=v.Value }
			if v.Key=="vcs.modified" && v.Value=="true" { b.VCSModified=true }
		}
	}
	path:="/proc/self/exe"
	if runtime.GOOS!="linux" { path,_=os.Executable() }
	if f,err:=os.Open(path); err==nil {
		defer f.Close()
		h:=sha256.New()
		if _,err=io.Copy(h,f); err==nil { b.SHA256=hex.EncodeToString(h.Sum(nil)) }
	}
	return b
}

func WithDaemonConfiguration(cfg DaemonConfiguration,build BuildIdentity) ServerOption {
	return func(s *Server){ s.configuration=&cfg; s.build=&build }
}

// CheckPaths is a non-mutating preflight, not a reservation or proof that
// a subsequent startup will succeed. In particular, disk space, permissions
// and the config can change after the check.
func (cfg DaemonConfiguration) CheckPaths() error {
	s:=cfg.Settings
	if err:=s.Validate(); err!=nil { return err }
	if s.Backend=="file" {
		if err:=validatePrivateDir(s.DataDir); err!=nil {
			if !os.IsNotExist(err) { return fmt.Errorf("data directory: %w",err) }
			parent:=filepath.Dir(s.DataDir)
			for {
				err=checkAncestors(parent)
				if err==nil { break }
				if !os.IsNotExist(err) || parent==filepath.Dir(parent) { return fmt.Errorf("data directory parent: %w",err) }
				parent=filepath.Dir(parent)
			}
		}
	}
	if s.LogFile!="" {
		if filepath.Clean(s.LogFile)==filepath.Clean(cfg.Path) { return fmt.Errorf("log file must not be the daemon configuration file") }
		if err:=checkAncestors(filepath.Dir(s.LogFile)); err!=nil { return fmt.Errorf("log file parent: %w",err) }
		if f,err:=OpenPrivateFile(s.LogFile,os.O_RDONLY); err==nil { f.Close() } else if !os.IsNotExist(err) { return fmt.Errorf("log file: %w",err) }
	}
	return nil
}
