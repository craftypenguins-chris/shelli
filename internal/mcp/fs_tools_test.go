package mcp

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/schovi/shelli/internal/daemon"
)

func TestMCPFileToolsUseGuardedSession(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("managed contexts require Linux")
	}
	hostBytes, err := exec.Command("hostname").Output()
	if err != nil {
		t.Fatal(err)
	}
	userBytes, err := exec.Command("id", "-un").Output()
	if err != nil {
		t.Fatal(err)
	}
	host, user := strings.TrimSpace(string(hostBytes)), strings.TrimSpace(string(userBytes))
	dir := t.TempDir()
	if err = os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := daemon.DaemonConfiguration{Settings: daemon.DaemonSettings{Policy: daemon.OperationPolicy{
		AllowFilesystemWrites: true, MaxSessions: 256, MaxActiveOperations: 64,
		MaxExecSeconds: 3600, MaxTaskSeconds: 86400, MaxPrivilegeTTLSeconds: 86400,
		MaxPrivilegeIdleSeconds: 86400, MaxContextDepth: 32,
	}, AuditMaxBytes: 16 * 1024 * 1024}}
	srv, err := daemon.NewServer(daemon.WithStorage(daemon.NewMemoryStorage(1024*1024)), daemon.WithSocketDir(dir), daemon.WithDaemonConfiguration(cfg, daemon.BuildIdentity{}))
	if err != nil {
		t.Fatal(err)
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Start() }()
	client := daemon.NewClientWithSocketPath(filepath.Join(dir, "shelli.sock"))
	deadline := time.Now().Add(2 * time.Second)
	for !client.Ping() {
		if time.Now().After(deadline) {
			t.Fatal("server did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Cleanup(func() {
		srv.Shutdown()
		select {
		case <-errCh:
		case <-time.After(2 * time.Second):
			t.Error("server did not shut down")
		}
	})
	const session = "mcp-files"
	if _, err = client.Create(session, daemon.CreateOptions{Guarded: true, ExpectHost: host, ExpectUser: user}); err != nil {
		t.Fatal(err)
	}
	st, err := client.ManagedContext(session)
	if err != nil || st == nil {
		t.Fatal(err)
	}
	prompt := "shelli-ready-" + st.InstanceID + ":"
	deadline = time.Now().Add(5 * time.Second)
	for {
		out, _, err := client.Read(session, "all", 0, 0)
		if err == nil && strings.Contains(out, prompt) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("shell not ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
	st, err = client.BindContext(session, 5)
	if err != nil {
		t.Fatal(err)
	}
	remoteDir := t.TempDir()
	if err = os.Chmod(remoteDir, 0700); err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(remoteDir, "note")
	if err = os.WriteFile(remote, []byte("alpha\n"), 0644); err != nil {
		t.Fatal(err)
	}
	reg := NewToolRegistry()
	reg.client = client
	pins := map[string]any{"name": session, "path": remote, "expect_instance": st.InstanceID, "expect_generation": st.Generation, "expect_context": st.Token}
	statRaw := callTool(t, reg, "fs_stat", pins)
	var meta daemon.FSMetadata
	if err = json.Unmarshal(statRaw, &meta); err != nil || meta.Size != 6 || meta.Version == "" {
		t.Fatalf("stat: %s %v", statRaw, err)
	}
	readRaw := callTool(t, reg, "fs_read", map[string]any{"name": session, "path": remote, "expect_instance": st.InstanceID, "expect_generation": st.Generation, "expect_context": st.Token, "length": 6})
	var read struct {
		ContentBase64 string `json:"content_base64"`
	}
	if err = json.Unmarshal(readRaw, &read); err != nil {
		t.Fatal(err)
	}
	got, err := base64.StdEncoding.DecodeString(read.ContentBase64)
	if err != nil || string(got) != "alpha\n" {
		t.Fatalf("read: %q %v", got, err)
	}
	dest := filepath.Join(t.TempDir(), "note")
	downRaw := callTool(t, reg, "fs_download", map[string]any{"name": session, "path": remote, "expect_instance": st.InstanceID, "expect_generation": st.Generation, "expect_context": st.Token, "local_path": dest})
	body, err := os.ReadFile(dest)
	if err != nil || string(body) != "alpha\n" || !strings.Contains(string(downRaw), `"size": 6`) {
		t.Fatalf("download: %q %s %v", body, downRaw, err)
	}
	_, err = reg.Call("fs_write", mustJSON(t, map[string]any{"name": session, "path": filepath.Join(remoteDir, "new"), "expect_instance": st.InstanceID, "expect_generation": st.Generation, "expect_context": st.Token, "create": true, "content_base64": base64.StdEncoding.EncodeToString([]byte("beta\n"))}))
	if err == nil || !strings.Contains(err.Error(), "filesystem_write_grant_required") {
		t.Fatalf("ungranted write: %v", err)
	}
	if _, err = client.FilesystemWriteGrant(session, st.InstanceID, st.Generation, st.Token, 300, false); err != nil {
		t.Fatal(err)
	}
	callTool(t, reg, "fs_write", map[string]any{"name": session, "path": filepath.Join(remoteDir, "new"), "expect_instance": st.InstanceID, "expect_generation": st.Generation, "expect_context": st.Token, "create": true, "content_base64": base64.StdEncoding.EncodeToString([]byte("beta\n"))})
	wrote, err := os.ReadFile(filepath.Join(remoteDir, "new"))
	if err != nil || string(wrote) != "beta\n" {
		t.Fatalf("write: %q %v", wrote, err)
	}
	_, err = reg.Call("fs_stat", mustJSON(t, map[string]any{"name": session, "path": remote, "expect_instance": st.InstanceID, "expect_generation": st.Generation, "expect_context": "not-the-context"}))
	if err == nil || !strings.Contains(err.Error(), "machine context expectation mismatch") {
		t.Fatalf("context mismatch: %v", err)
	}
}

func callTool(t *testing.T, reg *ToolRegistry, name string, args map[string]any) []byte {
	t.Helper()
	res, err := reg.Call(name, mustJSON(t, args))
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || len(res.Content) == 0 {
		t.Fatal("empty tool result")
	}
	return []byte(res.Content[0].Text)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
