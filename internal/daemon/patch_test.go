package daemon

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyUnifiedDiff(t *testing.T) {
	src := []byte("alpha\nbeta\n")
	diff := []byte("--- note\n+++ note\n@@ -1,2 +1,2 @@\n alpha\n-beta\n+gamma\n")
	got, err := ApplyUnifiedDiff(src, diff)
	if err != nil || string(got) != "alpha\ngamma\n" { t.Fatalf("apply: %q %v", got, err) }
	if _, err = ApplyUnifiedDiff([]byte("other\n"), diff); err == nil || !strings.Contains(err.Error(), "PATCH_REJECTED") {
		t.Fatalf("mismatched diff accepted: %v", err)
	}
}

func TestFilesystemPatchKeepsVersionCheck(t *testing.T) {
	c, st, grant := setupArmoredWriteFixture(t)
	dir := privateTestDir(t)
	path := []byte(filepath.Join(dir, "note"))
	original := []byte("alpha\nbeta\n")
	guard := ShellGuard{Context: st.Token}
	grant()
	if _, err := c.FilesystemWrite("armored-write", FSWriteRequest{Backend: FSBackendInline, Path: path, Data: original, Create: true}, 20, guard, st.InstanceID, st.Generation); err != nil {
		t.Fatal(err)
	}
	meta, err := c.Filesystem("armored-write", FSRequest{Backend: FSBackendInline, Operation: "stat", Path: path, ExpectedInstance: st.InstanceID, ExpectedGeneration: st.Generation}, 10, guard)
	if err != nil || meta.Metadata == nil { t.Fatal(err) }
	diff := []byte("--- note\n+++ note\n@@ -1,2 +1,2 @@\n alpha\n-beta\n+gamma\n")
	updated, err := c.FilesystemPatch("armored-write", path, diff, FSBackendInline, 20, guard, st.InstanceID, st.Generation, meta.Metadata.Version)
	if err != nil { t.Fatal(err) }
	if updated.Version == meta.Metadata.Version { t.Fatal("version did not change") }
	body, err := os.ReadFile(string(path))
	if err != nil || !bytes.Equal(body, []byte("alpha\ngamma\n")) { t.Fatalf("patched bytes: %q %v", body, err) }
	changed := []byte("changed\n")
	if err = os.WriteFile(string(path), changed, 0600); err != nil { t.Fatal(err) }
	if _, err = c.FilesystemPatch("armored-write", path, diff, FSBackendInline, 20, guard, st.InstanceID, st.Generation, meta.Metadata.Version); err == nil || !strings.Contains(err.Error(), "CONFLICT") {
		t.Fatalf("stale patch accepted: %v", err)
	}
	body, err = os.ReadFile(string(path))
	if err != nil || !bytes.Equal(body, changed) { t.Fatalf("stale patch changed the file: %q %v", body, err) }
}
