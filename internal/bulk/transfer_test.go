package bulk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestBulkDownloadAndUploadOverOneMiB(t *testing.T) {
	dir := t.TempDir()
	bin := writeBulkStubs(t, dir)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHELLI_BULK_LOG", filepath.Join(dir, "log"))
	src := filepath.Join(dir, "source")
	body := bytes.Repeat([]byte("iso"), (1<<20)+1)
	if err := os.WriteFile(src, body, 0644); err != nil {
		t.Fatal(err)
	}
	var progress bytes.Buffer
	tr := Transfer{Transport: "ssh", Target: "cp-chris@files", Progress: &progress}
	dest := filepath.Join(dir, "downloaded")
	if err := tr.Download(context.Background(), src, dest); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("download mismatch: %v", err)
	}
	if !bytes.Contains(progress.Bytes(), []byte("progress")) {
		t.Fatalf("progress missing: %q", progress.String())
	}
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Getuid()) {
		t.Fatal("download owner is not the normal login")
	}
	uploaded := filepath.Join(dir, "uploaded")
	tr.Transport = "teleport"
	if err = tr.Upload(context.Background(), dest, uploaded); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(uploaded)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("upload mismatch: %v", err)
	}
	log, err := os.ReadFile(filepath.Join(dir, "log"))
	if err != nil || bytes.Contains(log, []byte("sudo")) || bytes.Contains(log, []byte("docker")) {
		t.Fatalf("bulk command used a privileged context: %s", log)
	}
}

func TestBulkCancelLeavesNoFile(t *testing.T) {
	dir := t.TempDir()
	bin := writeSlowStub(t, dir)
	t.Setenv("PATH", bin)
	var progress progressBuffer
	tr := Transfer{Transport: "ssh", Target: "files", Progress: &progress}
	ctx, cancel := context.WithCancel(context.Background())
	dest := filepath.Join(dir, "iso")
	done := make(chan error, 1)
	go func() { done <- tr.Download(ctx, "/tmp/missing-iso", dest) }()
	deadline := time.Now().Add(5 * time.Second)
	for !progress.Contains("progress") {
		if time.Now().After(deadline) {
			t.Fatal("progress was not visible before completion")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled download succeeded")
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatal("cancelled download published a file")
	}
}

func TestBulkCommandRejectsSessionFlags(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "shelli")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = filepath.Join("..", "..")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	for _, args := range [][]string{
		{"bulk", "download", "--sudo", "--transport", "ssh", "--target", "h", "/a", "/b"},
		{"bulk", "upload", "--container", "name", "--transport", "ssh", "--target", "h", "/a", "/b"},
		{"bulk", "download", "--expect-context", "tok", "--transport", "ssh", "--target", "h", "/a", "/b"},
	} {
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err == nil || !bytes.Contains(out, []byte("unknown flag")) {
			t.Fatalf("flag accepted: %v %s", err, out)
		}
	}
}

func TestBulkChecksumMismatchPublishesNothing(t *testing.T) {
	dir := t.TempDir()
	bin := writeBulkStubs(t, dir)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHELLI_BULK_LOG", filepath.Join(dir, "log"))
	t.Setenv("SHELLI_BULK_BAD_SUM", "1")
	src := filepath.Join(dir, "source")
	if err := os.WriteFile(src, []byte("payload"), 0644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "downloaded")
	tr := Transfer{Transport: "ssh", Target: "files", Progress: io.Discard}
	if err := tr.Download(context.Background(), src, dest); err == nil {
		t.Fatal("checksum mismatch was published")
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatal("checksum mismatch left a destination")
	}
}

func TestBulkWhileGuardedSessionIsInContainer(t *testing.T) {
	image := "registry.core.craftypenguins.ca/infrastructure/internal-apps/crafty-tools/main-cp-tools-app:latest"
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker is not available")
	}
	if exec.Command("docker", "image", "inspect", image).Run() != nil {
		t.Skip("local container image with bash is not available")
	}
	container := fmt.Sprintf("shelli-bulk-%d", os.Getpid())
	run := exec.Command("docker", "run", "-d", "--name", container, "--entrypoint", "sleep", image, "180")
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("start container: %v %s", err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", container).Run()
	})

	root := t.TempDir()
	runtime, err := os.MkdirTemp("/tmp", "sb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(runtime) })
	config := filepath.Join(runtime, "daemon.json")
	if err = os.WriteFile(config, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "shelli")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	stubs := writeBulkStubs(t, root)
	env := replaceEnv(os.Environ(), map[string]string{
		"TMPDIR":               runtime,
		"SHELLI_DAEMON_CONFIG": config,
		"PATH":                 stubs + string(os.PathListSeparator) + os.Getenv("PATH"),
		"SHELLI_BULK_LOG":      filepath.Join(root, "log"),
	})
	t.Cleanup(func() {
		cmd := exec.Command(bin, "kill", "bulk-container")
		cmd.Env = env
		_ = cmd.Run()
		cmd = exec.Command(bin, "daemon", "stop", "--force")
		cmd.Env = env
		_ = cmd.Run()
	})
	shelli := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			detail := out
			if ee, ok := err.(*exec.ExitError); ok {
				detail = append(detail, ee.Stderr...)
			}
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, detail)
		}
		return out
	}
	hostOut, err := exec.Command("hostname").Output()
	if err != nil {
		t.Fatal(err)
	}
	userOut, err := exec.Command("id", "-un").Output()
	if err != nil {
		t.Fatal(err)
	}
	host, user := strings.TrimSpace(string(hostOut)), strings.TrimSpace(string(userOut))
	shelli("daemon", "start")
	shelli("create", "bulk-container", "--guarded", "--expect-host", host, "--expect-user", user)
	shelli("context", "bulk-container", "--wait-ready", "--bind", "--timeout", "30")
	entered := shelli("enter", "bulk-container", "--docker", container, "--timeout", "90", "--json")
	var status struct {
		UID   string `json:"uid"`
		Depth int    `json:"depth"`
	}
	if err = json.Unmarshal(entered, &status); err != nil {
		t.Fatalf("enter status: %v %s", err, entered)
	}
	if status.UID != "0" || status.Depth < 1 {
		t.Fatalf("session is not inside the container: uid %s depth %d", status.UID, status.Depth)
	}
	t.Setenv("PATH", stubs+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHELLI_BULK_LOG", filepath.Join(root, "log"))
	src := filepath.Join(root, "source")
	body := bytes.Repeat([]byte("iso"), (1<<20)+1)
	if err = os.WriteFile(src, body, 0644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "downloaded")
	tr := Transfer{Transport: "ssh", Target: "files", Progress: io.Discard}
	if err = tr.Download(context.Background(), src, dest); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Getuid()) || stat.Uid == 0 {
		t.Fatalf("bulk file owner is uid %d, not the normal login", stat.Uid)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatal("download bytes do not match")
	}
}

type progressBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (p *progressBuffer) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buf.Write(b)
}

func (p *progressBuffer) Contains(needle string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return bytes.Contains(p.buf.Bytes(), []byte(needle))
}

func replaceEnv(base []string, values map[string]string) []string {
	out := make([]string, 0, len(base)+len(values))
	for _, item := range base {
		key, _, ok := strings.Cut(item, "=")
		if ok {
			if _, replaced := values[key]; replaced {
				continue
			}
		}
		out = append(out, item)
	}
	for key, value := range values {
		out = append(out, key+"="+value)
	}
	return out
}

func writeBulkStubs(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/bash
name=$(basename "$0")
printf '%s %s\n' "$name" "$*" >> "$SHELLI_BULK_LOG"
if [[ $name == tsh && $1 == scp ]]; then shift; name=scp; fi
if [[ $name == scp ]]; then
  echo progress >&2
  args=()
  while [[ $# -gt 0 ]]; do
    if [[ $1 == -o ]]; then shift 2; continue; fi
    args+=("$1"); shift
  done
  src=${args[0]}; dst=${args[1]}
  if [[ $src == *:* ]]; then cp "${src#*:}" "$dst"; else cp "$src" "${dst#*:}"; fi
  exit 0
fi
cmd="${@: -1}"
python3 - "$cmd" <<'PY'
import hashlib, os, shlex, sys
parts = shlex.split(sys.argv[1])
if os.environ.get("SHELLI_BULK_BAD_SUM") == "1" and parts[0] == "sha256sum":
    print("0" * 64 + "  " + parts[-1])
    raise SystemExit
if parts[0] == "sha256sum":
    path = parts[-1]
    h = hashlib.sha256(open(path, "rb").read()).hexdigest()
    print(f"{h}  {path}")
elif parts[0] == "rm":
    os.remove(parts[-1])
elif parts[0] == "ln":
    os.link(parts[1], parts[2])
    os.remove(parts[1])
else:
    sys.exit("unexpected " + parts[0])
PY
`
	for _, name := range []string{"scp", "ssh", "tsh"} {
		path := filepath.Join(bin, name)
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return bin
}

func writeSlowStub(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/bash\necho progress >&2\nexec /bin/sleep 30\n"
	for _, name := range []string{"scp", "ssh"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return bin
}
