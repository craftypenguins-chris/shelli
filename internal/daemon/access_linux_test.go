//go:build linux

package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Optional root-only test exercises the actual kernel credential boundary,
// even with the filesystem socket permissions deliberately relaxed.
func TestDaemonRejectsDifferentUID(t *testing.T) {
	if os.Geteuid() != 0 { t.Skip("requires root to launch a distinct local UID") }
	python,err := exec.LookPath("python3")
	if err != nil { t.Skip("python3 not installed") }
	dir,err := os.MkdirTemp("/tmp","shelli-peer-test-")
	if err != nil { t.Fatal(err) }
	defer os.RemoveAll(dir)
	s,err := NewServer(WithSocketDir(dir),WithStorage(NewMemoryStorage(1024)))
	if err != nil { t.Fatal(err) }
	done := make(chan error,1)
	go func(){ done <- s.Start() }()
	defer func(){ s.Shutdown(); select { case <-done: case <-time.After(3*time.Second): t.Error("daemon shutdown timed out") } }()
	path := filepath.Join(dir,"shelli.sock")
	c := NewClientWithSocketPath(path)
	deadline := time.Now().Add(3*time.Second)
	for !c.Ping() {
		if time.Now().After(deadline) { t.Fatal("daemon did not start") }
		time.Sleep(20*time.Millisecond)
	}
	if err := os.Chmod(dir,0755); err != nil { t.Fatal(err) }
	if err := os.Chmod(path,0666); err != nil { t.Fatal(err) }
	cmd := exec.Command(python,"-c",`
import socket, sys
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.settimeout(3)
s.connect(sys.argv[1])
try:
    s.sendall(b'{"action":"ping"}\n')
    data = s.recv(4096)
except (ConnectionResetError, BrokenPipeError):
    data = b''
if data:
    raise SystemExit("unauthorized UID received response")
`,path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential:&syscall.Credential{Uid:65534,Gid:65534}}
	if out,err := cmd.CombinedOutput(); err != nil { t.Fatalf("different-UID test: %v %s",err,out) }
	if err := os.Chmod(dir,0700); err != nil { t.Fatal(err) }
	if err := os.Chmod(path,0600); err != nil { t.Fatal(err) }
	if !c.Ping() { t.Fatal("authorized client rejected after unauthorized request") }
}
