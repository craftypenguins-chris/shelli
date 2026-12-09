package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strconv"
	"strings"
)

const MaxFSRead = 60*1024
const MaxFSInlineFile = 1024*1024
const MaxFSDirectoryEntries = 1000

const FSBackendInline = "inline-gnu"
const FSBackendArmored = "armored-pty-v2"

type FSRequest struct {
	Backend string `json:"backend,omitempty"`
	Operation string `json:"operation"`
	Path []byte `json:"path_base64,omitempty"`
	Offset int64 `json:"offset,omitempty"`
	Length int `json:"length,omitempty"`
	ExpectedVersion string `json:"expected_version,omitempty"`
	ExpectedInstance string `json:"expected_instance,omitempty"`
	ExpectedGeneration int `json:"expected_generation,omitempty"`
}

type FSMetadata struct {
	Type string `json:"type"`
	Size int64 `json:"size"`
	Mode uint32 `json:"mode"`
	UID uint64 `json:"uid"`
	GID uint64 `json:"gid"`
	Device uint64 `json:"device"`
	Inode uint64 `json:"inode"`
	MTime string `json:"mtime"`
	CTime string `json:"ctime"`
	Version string `json:"version"`
}

type FSEntry struct {
	Name []byte `json:"name_base64"`
	Type string `json:"type"`
}

type FSResult struct {
	Operation string `json:"operation"`
	Backend string `json:"backend"`
	OperationID string `json:"operation_id"`
	InstanceID string `json:"instance_id"`
	ContextGeneration int `json:"context_generation"`
	Path []byte `json:"path_base64,omitempty"`
	Metadata *FSMetadata `json:"metadata,omitempty"`
	Entries []FSEntry `json:"entries"`
	Data []byte `json:"content_base64"`
	MaxChunk int `json:"-"`
	Offset int64 `json:"offset"`
	EOF bool `json:"eof"`
	SHA256 string `json:"sha256,omitempty"`
	MaxReadBytes int `json:"max_read_bytes"`
	MaxFileBytes int `json:"max_file_bytes"`
	MaxEntries int `json:"max_entries"`
}

func (r FSRequest) validate() error {
	if r.Backend!="" && r.Backend!=FSBackendInline && r.Backend!=FSBackendArmored { return fmt.Errorf("UNSUPPORTED_BACKEND") }
	if r.ExpectedGeneration<0 || (r.ExpectedInstance=="")!=(r.ExpectedGeneration==0) || (r.ExpectedInstance!="" && !taskIDPattern.MatchString(r.ExpectedInstance)) { return fmt.Errorf("INVALID_CONTEXT: instance and generation must be pinned together") }
	if r.ExpectedVersion!="" {
		if len(r.ExpectedVersion)!=64 { return fmt.Errorf("INVALID_VERSION") }
		if _,err:=hex.DecodeString(r.ExpectedVersion); err!=nil { return fmt.Errorf("INVALID_VERSION") }
	}
	if r.Operation=="capabilities" {
		if len(r.Path)!=0 || r.Offset!=0 || r.Length!=0 || r.ExpectedVersion!="" { return fmt.Errorf("INVALID_REQUEST") }
		return nil
	}
	p:=string(r.Path)
	if len(p)==0 || len(p)>512 || p[0]!='/' || strings.ContainsRune(p,0) || path.Clean(p)!=p { return fmt.Errorf("INVALID_PATH: absolute canonical path of at most 512 bytes required") }
	for _,prefix:=range []string{"/proc","/sys","/dev"} {
		if p==prefix || strings.HasPrefix(p,prefix+"/") { return fmt.Errorf("UNSUPPORTED_PATH: pseudo-filesystem excluded") }
	}
	switch r.Operation {
	case "read":
		if r.Offset<0 || r.Offset>MaxFSInlineFile || r.Length<0 || r.Length>MaxFSRead { return fmt.Errorf("INVALID_RANGE") }
	case "stat","ls","checksum":
		if r.Offset!=0 || r.Length!=0 { return fmt.Errorf("INVALID_REQUEST") }
	default: return fmt.Errorf("UNSUPPORTED_OPERATION")
	}
	return nil
}

// GNU stat emits only numeric fields and timestamps, never filenames.
// The producer runs inside a subshell in the existing private protocol.
// It cannot execute user-supplied commands. Literal byte paths use the
// same single-line Bash quoting as guarded execution.
const fsStatFormat="%f|%s|%u|%g|%d|%i|%y|%z"
const fsErrorHelper="e(){ builtin printf 'ERR\\000%s\\000' \"$1\"; exit 0; }; "
const fsPathChecks="q=${p%/*}; while [[ -n $q ]]; do [[ ! -L $q ]] || e SYMLINK; q=${q%/*}; done; "
// Ubuntu 25.10+ may default to Rust coreutils, whose dd can reject
// non-UTF-8 argv. Select the co-installed GNU tools without changing PATH
// or the host provider. Ordinary GNU installations use their usual names.
const fsTools="D=dd; S=stat; [[ ! -x /usr/bin/gnudd ]] || D=/usr/bin/gnudd; [[ ! -x /usr/bin/gnustat ]] || S=/usr/bin/gnustat; "
const fsGNUReadCheck="v=$(command \"$D\" --version) || e UNSUPPORTED; case $v in 'dd (coreutils)'*|'dd (GNU coreutils)'*|'gnudd (coreutils)'*|'gnudd (GNU coreutils)'*) ;; *) e UNSUPPORTED;; esac; "
const fsStatHelper="m(){ command \"$S\" --printf '"+fsStatFormat+"' -- \"$p\"; }; "

func fsProducer(r FSRequest) (string,error) {
	if err:=r.validate(); err!=nil { return "",err }
	if r.Operation=="capabilities" {
		return "( "+fsErrorHelper+fsTools+fsGNUReadCheck+"command \"$S\" --printf '%f' -- / >/dev/null && command \"$S\" -f -c %T -- / >/dev/null && command find -P / -maxdepth 0 -printf '%y\\000%f\\000' >/dev/null && command \"$D\" if=/dev/null iflag=skip_bytes,count_bytes,fullblock,nofollow,nonblock skip=0 count=0 status=none >/dev/null && command sha256sum </dev/null >/dev/null && command base64 -w0 </dev/null >/dev/null || e UNSUPPORTED; builtin printf 'OK\\000GNU\\000' )",nil
	}
	pre:="( "+fsErrorHelper+fsTools+"p="+bashQuote(string(r.Path))+"; "+fsPathChecks+fsStatHelper+
		"a=$(m) || e NOT_FOUND_OR_DENIED; "
	ok:="builtin printf 'OK\\000%s\\000' \"$a\""
	stable:="b=$(m) && [[ $a == \"$b\" ]] || e CONFLICT; "
	fscheck:="t=$(command \"$S\" -f -c %T -- \"$p\") || e NOT_FOUND_OR_DENIED; case $t in proc|sysfs|devpts|devtmpfs|debugfs|tracefs|securityfs|cgroup*|bpf|configfs|nsfs|mqueue|fusectl|autofs) e UNSUPPORTED_PATH;; esac; "
	switch r.Operation {
	case "stat":
		return pre+ok+" )",nil
	case "ls":
		return pre+"[[ ! -L $p && -d $p ]] || e NOT_DIRECTORY; "+fscheck+
			"x=$(command find -P \"$p\" -mindepth 1 -maxdepth 1 -printf '%y\\000%f\\000' | command head -c 65537 | command base64 -w0) || e LIST_FAILED; "+
			stable+ok+"; builtin printf '%s' \"$x\" | command base64 -d )",nil
	case "read","checksum":
		pre+="[[ ! -L $p && -f $p ]] || e NOT_REGULAR; "+fscheck+fsGNUReadCheck+
			"n=${a#*|}; n=${n%%|*}; [[ $n =~ ^[0-9]+$ && $n -le 1048576 ]] || e TOO_LARGE; "
		if r.Operation=="read" {
			pre+=fmt.Sprintf("x=$(command \"$D\" if=\"$p\" iflag=skip_bytes,count_bytes,fullblock,nofollow,nonblock skip=%d count=%d status=none | command base64 -w0) || e READ_FAILED; ",r.Offset,r.Length)
			return pre+stable+ok+"; builtin printf '%s' \"$x\" | command base64 -d )",nil
		}
		return pre+"x=$(command \"$D\" if=\"$p\" iflag=count_bytes,fullblock,nofollow,nonblock count=1048577 status=none | command sha256sum) || e READ_FAILED; "+stable+ok+"; builtin printf '%s' \"${x%% *}\" )",nil
	}
	return "",fmt.Errorf("UNSUPPORTED_OPERATION")
}

func fsVersion(raw []byte,r FSResult) string {
	h:=sha256.New()
	fmt.Fprintf(h,"%s:%d:%d:",r.InstanceID,r.ContextGeneration,len(r.Path))
	h.Write(r.Path)
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))
}

func parseFSMetadata(raw []byte,r FSResult) (*FSMetadata,error) {
	f:=strings.Split(string(raw),"|")
	if len(f)!=8 || len(raw)>1024 { return nil,fmt.Errorf("INTEGRITY: invalid file metadata") }
	mode,e:=strconv.ParseUint(f[0],16,32)
	if e!=nil { return nil,fmt.Errorf("INTEGRITY: mode") }
	n:=make([]uint64,5)
	for i:=range n { n[i],e=strconv.ParseUint(f[i+1],10,64); if e!=nil { return nil,fmt.Errorf("INTEGRITY: numeric metadata") } }
	if n[0]>1<<63-1 || f[6]=="" || f[7]=="" { return nil,fmt.Errorf("INTEGRITY: metadata") }
	kind:=map[uint64]string{0100000:"file",0040000:"directory",0120000:"symlink",0010000:"fifo",0020000:"character",0060000:"block",0140000:"socket"}[mode&0170000]
	if kind=="" { return nil,fmt.Errorf("INTEGRITY: file type") }
	return &FSMetadata{Type:kind,Size:int64(n[0]),Mode:uint32(mode&07777),UID:n[1],GID:n[2],Device:n[3],Inode:n[4],MTime:f[6],CTime:f[7],Version:fsVersion(raw,r)},nil
}

func decodeFS(req FSRequest,m MachineResult) (FSResult,error) {
	backend:=req.Backend
	if backend=="" { backend=FSBackendInline }
	r:=FSResult{Operation:req.Operation,Backend:backend,OperationID:m.OperationID,InstanceID:m.InstanceID,ContextGeneration:m.ContextGeneration,Path:req.Path,Offset:req.Offset,MaxReadBytes:MaxFSRead,MaxFileBytes:MaxFSInlineFile,MaxEntries:MaxFSDirectoryEntries}
	if !taskIDPattern.MatchString(m.OperationID) || !taskIDPattern.MatchString(m.InstanceID) || m.ContextGeneration<1 || len(m.Data)!=m.Size || m.Size>MaxMachinePayload { return r,fmt.Errorf("INTEGRITY: invalid machine envelope") }
	digest:=sha256.Sum256(m.Data)
	if hex.EncodeToString(digest[:])!=m.SHA256 { return r,fmt.Errorf("INTEGRITY: machine checksum") }
	if req.ExpectedInstance!="" && (r.InstanceID!=req.ExpectedInstance || r.ContextGeneration!=req.ExpectedGeneration) { return r,fmt.Errorf("CONTEXT_MISMATCH") }
	fields:=bytes.SplitN(m.Data,[]byte{0},3)
	if len(fields)!=3 { return r,fmt.Errorf("INTEGRITY: invalid filesystem payload") }
	if string(fields[0])=="ERR" && len(fields[2])==0 {
		switch string(fields[1]) {
		case "UNSUPPORTED","SYMLINK","NOT_FOUND_OR_DENIED","NOT_DIRECTORY","NOT_REGULAR","UNSUPPORTED_PATH","LIST_FAILED","CONFLICT","TOO_LARGE","READ_FAILED":
			return r,fmt.Errorf("%s",fields[1])
		}
	}
	if string(fields[0])!="OK" { return r,fmt.Errorf("INTEGRITY: invalid filesystem status") }
	if req.Operation=="capabilities" {
		if string(fields[1])!="GNU" || len(fields[2])!=0 { return r,fmt.Errorf("INTEGRITY: capabilities") }
		return r,nil
	}
	var err error
	r.Metadata,err=parseFSMetadata(fields[1],r)
	if err!=nil { return r,err }
	if req.ExpectedVersion!="" && r.Metadata.Version!=req.ExpectedVersion { return r,fmt.Errorf("CONFLICT: file version changed") }
	data:=fields[2]
	switch req.Operation {
	case "stat":
		if len(data)!=0 { return r,fmt.Errorf("INTEGRITY: unexpected metadata payload") }
	case "read":
		if r.Metadata.Type!="file" || r.Metadata.Size>MaxFSInlineFile || int64(len(data))!=min(int64(req.Length),max(int64(0),r.Metadata.Size-req.Offset)) { return r,fmt.Errorf("INTEGRITY: range length") }
		r.Data=data
		r.EOF=req.Offset+int64(len(data))>=r.Metadata.Size
		d:=sha256.Sum256(data); r.SHA256=hex.EncodeToString(d[:])
	case "checksum":
		if r.Metadata.Type!="file" || r.Metadata.Size>MaxFSInlineFile || len(data)!=64 { return r,fmt.Errorf("INTEGRITY: checksum") }
		if _,err:=hex.DecodeString(string(data)); err!=nil { return r,fmt.Errorf("INTEGRITY: checksum") }
		r.SHA256=string(data)
	case "ls":
		if r.Metadata.Type!="directory" { return r,fmt.Errorf("INTEGRITY: directory type") }
		r.Entries=make([]FSEntry,0)
		for len(data)>0 {
			part:=bytes.SplitN(data,[]byte{0},3)
			if len(part)!=3 || len(part[0])!=1 || len(part[1])==0 || bytes.Contains(part[1],[]byte{'/'}) { return r,fmt.Errorf("INTEGRITY: directory entry") }
			kind:=map[byte]string{'f':"file",'d':"directory",'l':"symlink",'p':"fifo",'b':"block",'c':"character",'s':"socket",'?':"unknown"}[part[0][0]]
			if kind=="" { return r,fmt.Errorf("INTEGRITY: directory entry type") }
			if len(r.Entries)>=MaxFSDirectoryEntries { return r,fmt.Errorf("TOO_LARGE: directory entry limit") }
			r.Entries=append(r.Entries,FSEntry{Name:part[1],Type:kind})
			data=part[2]
		}
	}
	return r,nil
}

func (s *Server) handleFilesystem(req Request) Response {
	if req.FS==nil || req.TimeoutSec<1 || req.TimeoutSec>30 { return Response{Error:"INVALID_REQUEST: filesystem timeout 1–30 seconds required"} }
	producer,err:=fsProducer(*req.FS)
	if err!=nil { return Response{Error:err.Error()} }
	if req.FS.Backend==FSBackendArmored { return Response{Error:"INVALID_REQUEST: armored backend requires its own RPC action"} }
	id,err:=newFrameID()
	if err!=nil { return Response{Error:"operation ID unavailable"} }
	resp:=s.runMachine(req,id,producer)
	if !resp.Success { return resp }
	m,ok:=resp.Data.(MachineResult)
	if !ok { return Response{Error:"INTEGRITY: invalid internal response"} }
	if _,err=decodeFS(*req.FS,m); err!=nil { return Response{Error:err.Error()} }
	return resp
}

func (c *Client) Filesystem(name string,req FSRequest,timeout int,guard ShellGuard) (FSResult,error) {
	if err:=req.validate(); err!=nil { return FSResult{},err }
	if timeout<1 || timeout>30 { return FSResult{},fmt.Errorf("INVALID_REQUEST: timeout 1–30 seconds required") }
	action:="filesystem-readonly"
	if req.Backend==FSBackendArmored { action="filesystem-stream-readonly" }
	m,err:=decodeTask[MachineResult](c.send(Request{Action:action,Name:name,FS:&req,TimeoutSec:timeout,ExpectHost:guard.Host,ExpectUser:guard.User,ExpectContext:guard.Context}))
	if err!=nil { return FSResult{},err }
	return decodeFS(req,m)
}
