package daemon

import (
	"os/exec"
	"strings"
	"testing"
)

func TestShellFramePersistentState(t *testing.T) {
	script := shellFrame("first", "cd /; export SHELLI_TEST='hello world'") +
		shellFrame("second", "printf '%s:%s' \"$PWD\" \"$SHELLI_TEST\"; false")
	raw, err := exec.Command("bash", "-c", script).Output()
	if err != nil { t.Fatal(err) }
	a, ok := parseShellFrame(string(raw), "first")
	if !ok || a.ExitCode != 0 { t.Fatalf("first: %+v", a) }
	b, ok := parseShellFrame(string(raw), "second")
	if !ok || b.ExitCode != 1 || b.Output != "/:hello world" { t.Fatalf("second: %+v", b) }
}

func TestShellFrameQuoting(t *testing.T) {
	input := "printf '%s' \"a'b\\\\c\"\nprintf '%s' 'é'"
	raw, err := exec.Command("bash", "-c", shellFrame("quote", input)).Output()
	if err != nil { t.Fatal(err) }
	r, ok := parseShellFrame(string(raw), "quote")
	if !ok || r.ExitCode != 0 || r.Output != "a'b\\cé" { t.Fatalf("%+v", r) }
}

func TestShellFrameIncomplete(t *testing.T) {
	wire := shellFrame("test", "sleep 10")
	if _, ok := parseShellFrame(wire, "test"); ok { t.Fatal("echo matched frame") }
	r, ok := parseShellFrame("\x1etest:B\x1fpartial", "test")
	if ok || r.Completed || !strings.Contains(r.Output, "partial") { t.Fatalf("%+v", r) }
}
