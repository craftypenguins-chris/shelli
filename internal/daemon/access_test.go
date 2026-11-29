package daemon

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPrivateDirectoryValidation(t *testing.T) {
	base := privateTestDir(t)
	private := filepath.Join(base,"private")
	if err := EnsurePrivateDir(private); err != nil { t.Fatal(err) }
	if err := EnsurePrivateDir(private); err != nil { t.Fatal(err) }
	info,err := os.Stat(private)
	if err != nil || info.Mode().Perm() != 0700 { t.Fatalf("private mode: %v %v",info,err) }
	insecure := filepath.Join(base,"insecure")
	if err := os.Mkdir(insecure,0700); err != nil { t.Fatal(err) }
	if err := os.Chmod(insecure,0755); err != nil { t.Fatal(err) }
	if err := EnsurePrivateDir(insecure); err == nil { t.Fatal("accepted insecure directory") }
	alias := filepath.Join(base,"alias")
	if err := os.Symlink(private,alias); err != nil { t.Fatal(err) }
	if err := EnsurePrivateDir(alias); err == nil { t.Fatal("accepted symlink directory") }
	parent := filepath.Join(base,"writable")
	if err := os.Mkdir(parent,0700); err != nil { t.Fatal(err) }
	if err := os.Chmod(parent,0777); err != nil { t.Fatal(err) }
	if err := EnsurePrivateDir(filepath.Join(parent,"child")); err == nil { t.Fatal("accepted unsafe writable ancestor") }
}

func TestPrivateFileRejectsUnsafeInodesBeforeTruncation(t *testing.T) {
	base := privateTestDir(t)
	target := filepath.Join(base,"target")
	if err := os.WriteFile(target,[]byte("preserve"),0600); err != nil { t.Fatal(err) }
	alias := filepath.Join(base,"symlink")
	if err := os.Symlink(target,alias); err != nil { t.Fatal(err) }
	f,err := OpenPrivateFile(alias,os.O_WRONLY|os.O_TRUNC)
	if err == nil { f.Close(); t.Fatal("accepted symlink") }
	link := filepath.Join(base,"hardlink")
	if err := os.Link(target,link); err != nil { t.Fatal(err) }
	f,err = OpenPrivateFile(target,os.O_WRONLY|os.O_TRUNC)
	if err == nil { f.Close(); t.Fatal("accepted hard-linked file") }
	if err := os.Remove(link); err != nil { t.Fatal(err) }
	if err := os.Chmod(target,0644); err != nil { t.Fatal(err) }
	f,err = OpenPrivateFile(target,os.O_WRONLY|os.O_TRUNC)
	if err == nil { f.Close(); t.Fatal("accepted public file") }
	data,err := os.ReadFile(target)
	if err != nil || string(data) != "preserve" { t.Fatalf("unsafe inode modified: %q %v",data,err) }
	if err := os.Chmod(target,0600); err != nil { t.Fatal(err) }
	f,err = OpenPrivateFile(target,os.O_WRONLY|os.O_TRUNC)
	if err != nil { t.Fatal(err) }
	f.Close()
	data,err = os.ReadFile(target)
	if err != nil || len(data) != 0 { t.Fatalf("valid truncation failed: %q %v",data,err) }
}

func TestPrivateSocketAndStartupRefusal(t *testing.T) {
	c,cleanup := setupTestServer(t)
	defer cleanup()
	path := c.customSocketPath
	info,err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0600 || info.Mode()&os.ModeSocket == 0 { t.Fatalf("socket mode: %v %v",info,err) }
	if !c.Ping() { t.Fatal("same UID rejected") }
	base := privateTestDir(t)
	regular := filepath.Join(base,"shelli.sock")
	if err := os.WriteFile(regular,[]byte("do not unlink"),0600); err != nil { t.Fatal(err) }
	s,err := NewServer(WithSocketDir(base),WithStorage(NewMemoryStorage(1024)))
	if err != nil { t.Fatal(err) }
	defer s.Shutdown()
	if err := s.Start(); err == nil { t.Fatal("started over non-socket path") }
	data,err := os.ReadFile(regular)
	if err != nil || string(data) != "do not unlink" { t.Fatalf("non-socket changed: %q %v",data,err) }
	if _,err := DialPrivateSocket(regular,time.Second); err == nil { t.Fatal("accepted regular file as socket") }
	alias := filepath.Join(base,"alias.sock")
	if err := os.Symlink(path,alias); err != nil { t.Fatal(err) }
	if _,err := DialPrivateSocket(alias,time.Second); err == nil { t.Fatal("accepted socket symlink") }
	// Both ends are the test UID; Linux verifies kernel peer credentials.
	conn,err := net.Dial("unix",path)
	if err != nil { t.Fatal(err) }
	defer conn.Close()
	if err := verifyPeer(conn); err != nil { t.Fatal(err) }
}

func TestFileStorageRejectsUnsafeHistory(t *testing.T) {
	base := privateTestDir(t)
	path := filepath.Join(base,"history.out")
	target := filepath.Join(base,"unrelated")
	if err := os.WriteFile(target,[]byte("unchanged"),0600); err != nil { t.Fatal(err) }
	if err := os.Symlink(target,path); err != nil { t.Fatal(err) }
	if _,err := NewFileStorage(base); err == nil { t.Fatal("accepted symlink history") }
	data,err := os.ReadFile(target)
	if err != nil || string(data) != "unchanged" { t.Fatalf("unrelated file modified: %q %v",data,err) }
}
