package daemon

// The manifest is independently digest-pinned at bootstrap. It contains
// only daemon-built argv for the four fixed staged-write operations.
// Each trigger is a separate authorization boundary. The worker never
// interprets packet content as shell syntax or arbitrary executable code.
const filesystemTransactionHelper = `
import os,sys,tty,termios,signal,hashlib,base64,subprocess,json,re
magic=b"SLA2"+sys.argv[1].encode("ascii")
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
 x=header(k,q,len(b))+hashlib.sha256(b).hexdigest().encode()+base64.urlsafe_b64encode(b).rstrip(b"=")
 while x:
  n=os.write(1,x)
  if n<=0: raise OSError()
  x=x[n:]
def recv(h,k,q,n):
 if h[:53]!=header(k,q,n): raise ValueError()
 b=read((n*4+2)//3)
 d=base64.b64decode(b+b"="*((-len(b))%4),altchars=b"-_",validate=True)
 if len(d)!=n or base64.urlsafe_b64encode(d).rstrip(b"=")!=b or hashlib.sha256(d).hexdigest().encode()!=h[53:]: raise ValueError()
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
 if hashlib.sha256(raw).hexdigest()!=pin: raise ValueError()
 plan=json.loads(raw)
 if set(plan)!={"S","W","C","D","H"}: raise ValueError()
 total=int(plan["C"][8]); off=0; idx=0
 if not 0<=total<=1048576 or len(plan["H"])!=(total+32767)//32768: raise ValueError()
 digest=hashlib.sha256(raw)
 send(b"H",1,hashlib.sha256(raw).digest())
 env=os.environ.copy()
 env["LC_ALL"]="C"
 state="initial"
 pins=None
 for q in range(2,38):
  h=read(117)
  if h[:37]==magic+b"Q":
   if state not in ("initial","done") or recv(h,b"Q",q,32)!=digest.digest(): raise ValueError()
   send(b"A",q,digest.digest())
   ok=True
   break
  n=int(h[45:53],16)
  if not 1<=n<=32769: raise ValueError()
  msg=recv(h,b"P",q,n); op=msg[:1].decode("ascii")
  if op not in {"initial":"S","staged":"WCD","appended":"WCD","rejected":"D","done":""}[state]: raise ValueError()
  if op=="W":
   b=msg[1:]
   if not 0<len(b)==min(32768,total-off) or hashlib.sha256(b).hexdigest()!=plan["H"][idx]: raise ValueError()
  elif n!=1 or op=="C" and off!=total: raise ValueError()
  argv=plan[op][:]
  if op!="S":
   if pins is None or argv[5:7]!=["-","-"]: raise ValueError()
   argv[5:7]=pins
  if op=="W": argv[7:9]=[base64.b64encode(b).decode("ascii"),str(off)]
  p=subprocess.Popen(argv,stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,env=env,start_new_session=True)
  result=p.stdout.read(1025)
  if len(result)>1024: raise ValueError()
  rc=p.wait()
  p=None
  if rc!=0: raise ValueError()
  if op=="S":
   m=re.fullmatch(rb"OK:([0-9]{1,20}:[0-9]{1,20}):([0-9]{1,20}:[0-9]{1,20})",result)
   if m:
    pins=[x.decode("ascii") for x in m.groups()]
    state="staged"
   else: state="done"
  elif op=="W":
   state="appended" if result==b"OK" else "rejected"
   if state=="appended": off+=len(b); idx+=1
  elif op=="C": state="rejected" if result.startswith(b"ERR:") else "done"
  else: state="done"
  digest.update(hashlib.sha256(result).digest())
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
