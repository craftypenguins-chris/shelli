package daemon

// Constant diagnostic only: no client code or arbitrary file data is executed.
// The helper lives in the current foreground shell's PTY until CLOSE.
const rawProbeHelper = `
import os,sys,tty,termios,signal,struct,hashlib
magic=b"SLR1"+sys.argv[1].encode("ascii")
size=int(sys.argv[2])
def expire(*a): raise TimeoutError()
def read(n):
 b=bytearray()
 while len(b)<n:
  x=os.read(0,n-len(b))
  if not x: raise EOFError()
  b.extend(x)
 return bytes(b)
def send(k,q,b):
 x=magic+k+struct.pack("!II",q,len(b))+hashlib.sha256(b).digest()+b
 while x:
  n=os.write(1,x)
  if n<=0: raise OSError()
  x=x[n:]
def recv(k,q,n):
 h=read(77)
 if h[:37]!=magic+k or struct.unpack("!II",h[37:45])!=(q,n): raise ValueError()
 b=read(n)
 if hashlib.sha256(b).digest()!=h[45:]: raise ValueError()
 return b
if not (0<=size<=65536 and os.isatty(0) and os.isatty(1)): sys.exit(2)
old=termios.tcgetattr(0)
for sig in (signal.SIGALRM,signal.SIGTERM,signal.SIGHUP,signal.SIGINT): signal.signal(sig,expire)
signal.alarm(int(sys.argv[3]))
ok=False
try:
 tty.setraw(0,termios.TCSANOW)
 send(b"R",0,b"")
 data=recv(b"P",1,size)
 if data!=(bytes(range(256))*256)[:size]: raise ValueError()
 send(b"D",1,data)
 recv(b"Q",2,0)
 send(b"A",2,b"")
 ok=True
finally:
 signal.alarm(0)
 termios.tcsetattr(0,termios.TCSANOW if ok else termios.TCSAFLUSH,old)
`

