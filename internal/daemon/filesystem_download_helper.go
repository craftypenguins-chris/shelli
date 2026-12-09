package daemon

// Digest-pinned, daemon-generated read-only producer list. One foreground
// worker, one request at a time, no mutation or client executable source.
const filesystemDownloadHelper = `
import os,sys,tty,termios,signal,hashlib,base64,subprocess,json,zlib
magic=b"SLA2"+sys.argv[1].encode()
sha=hashlib.sha256
enc=lambda b:base64.urlsafe_b64encode(b).rstrip(b"=")
size=int(sys.argv[2])
pin=sys.argv[4]
def expire(*a): raise TimeoutError()
def read(n):
 b=bytearray()
 while len(b)<n:
  x=os.read(0,n-len(b))
  if not x: raise EOFError()
  b.extend(x)
 return bytes(b)
def header(k,q,n):
 return magic+k+("%08x%08x"%(q,n)).encode()
def send(k,q,b):
 x=header(k,q,len(b))+sha(b).hexdigest().encode()+enc(b)
 while x:
  n=os.write(1,x)
  if n<=0: raise OSError()
  x=x[n:]
def recv(h,k,q,n):
 if h[:53]!=header(k,q,n): raise ValueError()
 b=read((n*4+2)//3)
 d=base64.b64decode(b+b"="*((-len(b))%4),altchars=b"-_",validate=True)
 if len(d)!=n or enc(d)!=b or sha(d).hexdigest().encode()!=h[53:]: raise ValueError()
 return d
if not (0<size<=32768 and len(pin)==64 and os.isatty(0) and os.isatty(1)): sys.exit(2)
old=termios.tcgetattr(0)
for sig in (signal.SIGALRM,signal.SIGTERM,signal.SIGHUP,signal.SIGINT): signal.signal(sig,expire)
signal.alarm(int(sys.argv[3]))
ok=False
p=None
try:
 tty.setraw(0,termios.TCSANOW)
 send(b"R",0,b"")
 raw=recv(read(117),b"P",1,size)
 if sha(raw).hexdigest()!=pin: raise ValueError()
 z=zlib.decompressobj()
 decoded=z.decompress(raw,131073)
 if len(decoded)>131072 or not z.eof or z.unused_data or z.unconsumed_tail: raise ValueError()
 plan=json.loads(decoded)
 if not isinstance(plan,list) or not 1<=len(plan)<=19: raise ValueError()
 digest=sha(raw)
 send(b"H",1,sha(raw).digest())
 env=os.environ.copy()
 env.pop("BASH_ENV",None)
 env.pop("ENV",None)
 env["LC_ALL"]="C"
 for q in range(2,len(plan)+3):
  h=read(117)
  if h[:37]==magic+b"Q":
   if recv(h,b"Q",q,32)!=digest.digest(): raise ValueError()
   send(b"A",q,digest.digest())
   ok=True
   break
  if q-2>=len(plan) or recv(h,b"P",q,1)!=b"R": raise ValueError()
  p=subprocess.Popen(["bash","--noprofile","--norc","-c","set -o pipefail; "+plan[q-2]],stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,env=env,start_new_session=True)
  result=p.stdout.read(65537)
  if len(result)>65536: raise ValueError()
  rc=p.wait()
  p=None
  if rc!=0: raise ValueError()
  digest.update(sha(result).digest())
  send(b"F",q,result)
 if not ok: raise ValueError()
finally:
 signal.alarm(0)
 try:
  if p is not None and p.returncode is None:
   try: os.killpg(p.pid,signal.SIGKILL)
   except ProcessLookupError: pass
   p.wait()
 finally:
  termios.tcsetattr(0,termios.TCSANOW if ok else termios.TCSAFLUSH,old)
`
