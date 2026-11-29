//go:build linux

package daemon

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Use the connected socket's kernel-verified peer, not a process-name search.
// A pidfd prevents accidentally signaling a reused PID.
func (c *Client) stopLegacyDaemon() error {
	path := c.customSocketPath
	if path == "" {
		var err error
		path, err = SocketPath()
		if err != nil { return err }
	}
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name:path, Net:"unix"})
	if err != nil { return err }
	defer conn.Close()
	raw, err := conn.SyscallConn()
	if err != nil { return err }
	var cred *unix.Ucred
	var peerErr error
	if err = raw.Control(func(fd uintptr) {
		cred, peerErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil { return err }
	if peerErr != nil { return peerErr }
	if cred == nil || cred.Uid != uint32(os.Getuid()) || cred.Pid <= 1 || int(cred.Pid) == os.Getpid() {
		return fmt.Errorf("unexpected daemon socket peer")
	}
	pidfd, err := unix.PidfdOpen(int(cred.Pid), 0)
	if err != nil { return fmt.Errorf("open legacy daemon pidfd: %w", err) }
	defer unix.Close(pidfd)
	conn.SetDeadline(time.Now().Add(ClientDeadline))
	if err := json.NewEncoder(conn).Encode(Request{Action:"ping"}); err != nil { return err }
	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil { return err }
	if !resp.Success || resp.Data != "pong" { return fmt.Errorf("socket peer did not identify as Shelli") }
	if err := unix.PidfdSendSignal(pidfd, unix.SIGTERM, nil, 0); err != nil {
		return fmt.Errorf("stop legacy daemon: %w", err)
	}
	return nil
}
