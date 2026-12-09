package daemon

// Fixed helper: supports only echo and digest-verified close, not files or code.
const streamProbeHelper = `
import os,sys,tty,termios,signal,hashlib,base64
magic=b"SLA2"+sys.argv[1].encode("ascii")
total=int(sys.argv[2])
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
def recv(k,q,n):
 h=read(117)
 if h[:53]!=header(k,q,n): raise ValueError()
 b=read((n*4+2)//3)
 d=base64.b64decode(b+b"="*((-len(b))%4),altchars=b"-_",validate=True)
 if len(d)!=n or base64.urlsafe_b64encode(d).rstrip(b"=")!=b or hashlib.sha256(d).hexdigest().encode()!=h[53:]: raise ValueError()
 return d
if not (0<=total<=262144 and os.isatty(0) and os.isatty(1)): sys.exit(2)
old=termios.tcgetattr(0)
for sig in (signal.SIGALRM,signal.SIGTERM,signal.SIGHUP,signal.SIGINT): signal.signal(sig,expire)
signal.alarm(int(sys.argv[3]))
ok=False
try:
 tty.setraw(0,termios.TCSANOW)
 send(b"R",0,b"")
 digest=hashlib.sha256()
 q=1
 left=total
 while left:
  n=min(left,65536)
  d=recv(b"P",q,n)
  digest.update(d)
  send(b"D",q,d)
  left-=n
  q+=1
 if recv(b"Q",q,32)!=digest.digest(): raise ValueError()
 send(b"A",q,digest.digest())
 ok=True
finally:
 signal.alarm(0)
 termios.tcsetattr(0,termios.TCSANOW if ok else termios.TCSAFLUSH,old)
`
