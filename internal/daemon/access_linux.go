//go:build linux

package daemon

import (
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

func verifyPeer(conn net.Conn) error {
	u,ok := conn.(*net.UnixConn)
	if !ok { return fmt.Errorf("expected Unix socket peer") }
	raw,err := u.SyscallConn()
	if err != nil { return err }
	var cred *unix.Ucred
	var peerErr error
	if err := raw.Control(func(fd uintptr) {
		cred,peerErr = unix.GetsockoptUcred(int(fd),unix.SOL_SOCKET,unix.SO_PEERCRED)
	}); err != nil { return err }
	if peerErr != nil { return peerErr }
	if cred == nil || cred.Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("unauthorized Unix socket peer: expected effective UID %d",os.Geteuid())
	}
	return nil
}
