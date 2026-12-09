package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOnlyMountPinsContext(t *testing.T) {
	if _, err := os.Stat("/dev/fuse"); err != nil { t.Skip("FUSE device unavailable") }
	host, user := managedIdentity(t)
	c, cleanup := setupTestServer(t)
	defer cleanup()
	const session = "mount-test"
	st := createManaged(t, c, session, host, user, "")
	waitManagedPrompt(t, c, session, st)
	st, err := c.BindContext(session, 5)
	if err != nil { t.Fatal(err) }
	remote := privateTestDir(t)
	if err = os.WriteFile(filepath.Join(remote, "hello.txt"), []byte("remote-hello\n"), 0644); err != nil { t.Fatal(err) }
	local := privateTestDir(t)
	if err = os.WriteFile(filepath.Join(local, "SECRET"), []byte("local-secret\n"), 0644); err != nil { t.Fatal(err) }
	mnt, err := MountReadOnly(c, session, remote, local, ShellGuard{Context: st.Token}, st.InstanceID, st.Generation)
	if err != nil { t.Fatal(err) }
	defer mnt.Unmount()
	body, err := os.ReadFile(filepath.Join(local, "hello.txt"))
	if err != nil || string(body) != "remote-hello\n" { t.Fatalf("mounted read: %q %v", body, err) }
	names, err := os.ReadDir(local)
	if err != nil { t.Fatal(err) }
	for _, name := range names {
		if name.Name() == "SECRET" { t.Fatal("mount exposed the directory underneath") }
	}
	if err = os.WriteFile(filepath.Join(local, "hello.txt"), []byte("nope"), 0644); err == nil { t.Fatal("read-only mount accepted a write") }
	if _, err = c.EnterContext(session, "shell", "", false, 10); err != nil { t.Fatal(err) }
	if _, err = os.ReadFile(filepath.Join(local, "hello.txt")); err == nil { t.Fatal("mount still served files after the context changed") }
	if _, err = os.ReadFile(filepath.Join(local, "SECRET")); err == nil || !strings.Contains(err.Error(), "input/output error") && !os.IsNotExist(err) {
		// A missing name and an I/O error both mean the underlying file was not served.
		if err == nil { t.Fatal("context change exposed the directory underneath") }
	}
}
