//go:build linux

package daemon

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// PTY descriptors may have been returned to blocking mode by Fd(). Use
// one nonblocking syscall rather than relying on File.SetWriteDeadline.
// No remote or socket I/O is waited on while the server lock is held.
func writeTaskControl(f *os.File,input string) error {
	conn,err:=f.SyscallConn()
	if err!=nil { return err }
	var writeErr error
	err=conn.Control(func(fd uintptr){
		flags,e:=unix.FcntlInt(fd,unix.F_GETFL,0)
		if e!=nil { writeErr=e; return }
		if flags&unix.O_NONBLOCK==0 {
			if e=unix.SetNonblock(int(fd),true); e!=nil { writeErr=e; return }
			defer func(){ if e=unix.SetNonblock(int(fd),false); e!=nil { writeErr=e } }()
		}
		n,e:=unix.Write(int(fd),[]byte(input))
		if e!=nil { writeErr=e } else if n!=len(input) { writeErr=fmt.Errorf("short task control write") }
	})
	if err!=nil { return err }
	return writeErr
}

// Unlike the one-shot task control write, a private command line can be
// longer than the currently available PTY input space. Return the exact
// number accepted by the kernel; the caller may send only the unsent
// suffix under the same lease. EAGAIN/EINTR mean no bytes were accepted.
// Any other error (including failure to restore flags) is terminal.
func writePrivateChunk(f *os.File,data []byte) (n int,err error) {
	conn,err:=f.SyscallConn()
	if err!=nil { return 0,err }
	var writeErr error
	controlErr:=conn.Control(func(fd uintptr){
		flags,e:=unix.FcntlInt(fd,unix.F_GETFL,0)
		if e!=nil { writeErr=e; return }
		if flags&unix.O_NONBLOCK==0 {
			if e=unix.SetNonblock(int(fd),true); e!=nil { writeErr=e; return }
			defer func(){ if e=unix.SetNonblock(int(fd),false); e!=nil { writeErr=e } }()
		}
		n,e=unix.Write(int(fd),data)
		if n<0 { n=0 }
		if e!=nil && e!=unix.EAGAIN && e!=unix.EWOULDBLOCK && e!=unix.EINTR { writeErr=e }
	})
	if controlErr!=nil { return n,controlErr }
	return n,writeErr
}
