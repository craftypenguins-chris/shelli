package daemon

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"path"
	"strings"
)

const MaxFSWriteBytes = 4096
const MaxFSArmoredWriteBytes = 1024 * 1024
const fsArmoredWriteChunk = 32 * 1024

func FSWriteLimit(backend string) int {
	if backend==FSBackendArmored { return MaxFSArmoredWriteBytes }
	return MaxFSWriteBytes
}
const fsWriteChunk = 384

type FSWriteRequest struct {
	Backend string `json:"backend,omitempty"`
	Path []byte `json:"path_base64"`
	Data []byte `json:"data_base64"`
	Size int `json:"size,omitempty"`
	ContentSHA256 string `json:"content_sha256,omitempty"`
	ChunkSHA256 []string `json:"chunk_sha256,omitempty"`
	Create bool `json:"create"`
	ExpectedVersion string `json:"expected_version,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
}

type FSWriteResult struct {
	Backend string `json:"backend,omitempty"`
	OperationID string `json:"operation_id"`
	InstanceID string `json:"instance_id"`
	ContextGeneration int `json:"context_generation"`
	Size int `json:"size"`
	SHA256 string `json:"sha256"`
	Created bool `json:"created"`
	MaxChunk int `json:"-"`
}

func validFSDigest(s string) bool {
	if len(s)!=64 || strings.ToLower(s)!=s { return false }
	_,err:=hex.DecodeString(s)
	return err==nil
}

func (r FSWriteRequest) validate() error {
	if r.Backend!="" && r.Backend!=FSBackendInline && r.Backend!=FSBackendArmored { return fmt.Errorf("UNSUPPORTED_BACKEND") }
	if err:=(FSRequest{Operation:"stat",Path:r.Path}).validate(); err!=nil { return err }
	if string(r.Path)=="/" || strings.HasPrefix(path.Base(string(r.Path)),".shelli-stage-") || len(r.Data)>FSWriteLimit(r.Backend) { return fmt.Errorf("INVALID_REQUEST: destination or write size") }
	if r.Create {
		if r.ExpectedVersion!="" || r.ExpectedSHA256!="" { return fmt.Errorf("INVALID_REQUEST: create cannot include replacement expectations") }
	} else if !validFSDigest(r.ExpectedVersion) || !validFSDigest(r.ExpectedSHA256) { return fmt.Errorf("INVALID_REQUEST: replacement requires expected version and SHA-256") }
	return nil
}

// These scripts are constant, daemon-owned source, not client-provided code.
// Compression keeps the physical PTY frame bounded; no helper is installed.
// All paths are byte encoded and all opens are relative to a pinned parent FD.
const fsWriteCommon = `
import os,sys,base64,stat,hashlib,subprocess
def fail(code):
 print("ERR:"+code,end="")
 sys.exit(0)
def ident(s):
 return "%d:%d"%(s.st_dev,s.st_ino)
def signature(s):
 return (s.st_dev,s.st_ino,s.st_mode,s.st_uid,s.st_gid,s.st_nlink,s.st_size,s.st_mtime_ns,s.st_ctime_ns)
def private(s):
 return stat.S_ISREG(s.st_mode) and s.st_nlink==1
p=base64.b64decode(sys.argv[1],validate=True)
parent,leaf=os.path.split(p)
stage=b".shelli-stage-"+sys.argv[2].encode("ascii")
flags=os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW
try:
 d=os.open(b"/",flags)
 for part in parent.split(b"/"):
  if part:
   nd=os.open(part,flags,dir_fd=d)
   os.close(d)
   d=nd
except OSError: fail("PARENT_UNAVAILABLE")
pin=sys.argv[3]
if pin!="-" and ident(os.fstat(d))!=pin: fail("PARENT_CHANGED")
S="/usr/bin/gnustat" if os.access("/usr/bin/gnustat",os.X_OK) else "stat"
def openstage(mode):
 before=os.stat(stage,dir_fd=d,follow_symlinks=False)
 if ident(before)!=sys.argv[4] or not private(before): fail("STAGE_CHANGED")
 f=os.open(stage,mode|os.O_NOFOLLOW|os.O_NONBLOCK,dir_fd=d)
 s=os.fstat(f)
 if signature(s)!=signature(before): fail("STAGE_CHANGED")
 return f
def samepath(name,s):
 return signature(os.stat(name,dir_fd=d,follow_symlinks=False))==signature(s)
def digest(f,limit):
 os.lseek(f,0,os.SEEK_SET)
 h=hashlib.sha256()
 n=0
 while True:
  b=os.read(f,min(65536,limit+1-n))
  if not b: return h.hexdigest(),n
  n+=len(b)
  if n>limit: fail("TOO_LARGE")
  h.update(b)
`
const fsWriteStage = `
try:
 t=subprocess.check_output([S,"-f","-c","%T","/proc/self/fd/%d"%d],pass_fds=(d,)).strip()
 if t not in (b"ext2/ext3",b"xfs",b"btrfs",b"tmpfs",b"overlayfs",b"zfs"): fail("UNSUPPORTED_FILESYSTEM")
 if sys.argv[5]=="create":
  try: os.stat(leaf,dir_fd=d,follow_symlinks=False)
  except FileNotFoundError: pass
  else: fail("CONFLICT")
 os.umask(0o077)
 f=os.open(stage,os.O_WRONLY|os.O_CREAT|os.O_EXCL|os.O_NOFOLLOW,0o600,dir_fd=d)
except OSError: fail("STAGE_CREATE_FAILED")
s=os.fstat(f)
print("OK:"+ident(os.fstat(d))+":"+ident(s),end="")
`
const fsWriteAppend = `
f=openstage(os.O_WRONLY|os.O_APPEND)
b=base64.b64decode(sys.argv[5],validate=True)
s=os.fstat(f)
if s.st_size!=int(sys.argv[6]) or len(b)>384 or s.st_size+len(b)>4096: fail("STAGE_CHANGED")
try:
 n=os.write(f,b)
 if n!=len(b) or os.fstat(f).st_size!=s.st_size+n: fail("STAGE_WRITE_FAILED")
except OSError: fail("STAGE_WRITE_FAILED")
print("OK",end="")
`
const fsWriteCleanup = `
f=openstage(os.O_RDONLY)
if not samepath(stage,os.fstat(f)): fail("STAGE_CHANGED")
os.unlink(stage,dir_fd=d)
print("OK",end="")
`
// Select a publication script at construction time. A replacement
// never includes the create-only branch and vice versa. Keep the final
// old-file verification and publication in the same remote command.
const fsWriteCommit = `
f=openstage(os.O_RDONLY)
want=sys.argv[5]
size=int(sys.argv[6])
s=os.fstat(f)
if os.listxattr(f): fail("UNSUPPORTED_METADATA")
if digest(f,4096)!=(want,size) or not samepath(stage,s): fail("STAGE_CHANGED")
os.fsync(f)
`
const fsWriteReplaceChecks = `
try:
 before=os.stat(leaf,dir_fd=d,follow_symlinks=False)
 if not private(before): fail("UNSUPPORTED_METADATA")
 old=os.open(leaf,os.O_RDONLY|os.O_NOFOLLOW|os.O_NONBLOCK,dir_fd=d)
except OSError: fail("CONFLICT")
o=os.fstat(old)
if signature(o)!=signature(before): fail("CONFLICT")
if not private(o) or os.listxattr(old): fail("UNSUPPORTED_METADATA")
raw=subprocess.check_output([S,"-L","--printf","%f|%s|%u|%g|%d|%i|%y|%z","--","/proc/self/fd/%d"%old],pass_fds=(old,))
prefix=sys.argv[8].encode("ascii")
version=hashlib.sha256(prefix+p+raw).hexdigest()
if version!=sys.argv[9] or digest(old,1048576)[0]!=sys.argv[10] or not samepath(leaf,o) or signature(os.fstat(old))!=signature(o): fail("CONFLICT")
if os.listxattr(old): fail("UNSUPPORTED_METADATA")
`
const fsWritePublishCreate = `
if not samepath(stage,s): fail("STAGE_CHANGED")
try:
 try: os.link(stage,leaf,src_dir_fd=d,dst_dir_fd=d,follow_symlinks=False)
 except FileExistsError: fail("CONFLICT")
 os.unlink(stage,dir_fd=d)
 os.fsync(d)
except OSError:
 print("UNKNOWN",end="")
 sys.exit(0)
print("OK:"+want,end="")
`
const fsWritePublishReplace = `
if not samepath(stage,s): fail("STAGE_CHANGED")
try:
 os.fchmod(f,stat.S_IMODE(o.st_mode))
 os.fchown(f,o.st_uid,o.st_gid)
except OSError: fail("UNSUPPORTED_METADATA")
try:
 os.replace(stage,leaf,src_dir_fd=d,dst_dir_fd=d)
 os.fsync(d)
except OSError:
 print("UNKNOWN",end="")
 sys.exit(0)
print("OK:"+want,end="")
`

// Armored appends are independently digest-pinned 32 KiB chunks.
// The inline physical-frame limit remains unchanged.
func fsWriteAppendSource(armored bool) string {
	if armored { return strings.NewReplacer("len(b)>384","len(b)>32768","s.st_size+len(b)>4096","s.st_size+len(b)>1048576").Replace(fsWriteAppend) }
	return fsWriteAppend
}

func fsWriteArmoredCommitSource(create bool) string {
	return strings.Replace(fsWriteCommitSource(create),"digest(f,4096)","digest(f,1048576)",1)
}

func fsWriteCommitSource(create bool) string {
	if create { return fsWriteCommit+fsWritePublishCreate }
	return fsWriteCommit+fsWriteReplaceChecks+fsWritePublishReplace
}

func fsWriteArgv(source string,args ...string) []string {
	var buf bytes.Buffer
	z,_:=zlib.NewWriterLevel(&buf,zlib.BestCompression)
	_,_=z.Write([]byte(fsWriteCommon+source))
	_ = z.Close()
	encoded:=base64.StdEncoding.EncodeToString(buf.Bytes())
	code:="import zlib,base64;exec(zlib.decompress(base64.b64decode('"+encoded+"')))"
	return append([]string{"python3","-c",code},args...)
}

func fsWriteProducer(source string,args ...string) string {
	argv:=fsWriteArgv(source,args...)
	out:="command python3 -c "+bashQuote(argv[2])
	for _,arg:=range argv[3:] { out+=" "+fsWriteWord(arg) }
	return out
}

// These arguments are normally base64, hexadecimal, decimal or fixed
// mode/pin tokens. A nonempty word made exclusively of this alphabet
// has no Bash expansion or syntax. Everything else, including empty
// strings, still uses the existing exact byte quoting. This saves the
// nested quote overhead without weakening literal argument handling.
func fsWriteWord(arg string) string {
	if arg=="" { return bashQuote(arg) }
	for i:=0;i<len(arg);i++ {
		c:=arg[i]
		if !(c>='a' && c<='z' || c>='A' && c<='Z' || c>='0' && c<='9' || strings.ContainsRune("+/=:-_",rune(c))) { return bashQuote(arg) }
	}
	return arg
}

func fsWriteArgs(r FSWriteRequest,id,parentPin,stagePin string,extra ...string) []string {
	return append([]string{base64.StdEncoding.EncodeToString(r.Path),id,parentPin,stagePin},extra...)
}

func fsWriteHash(b []byte) string {
	h:=sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
