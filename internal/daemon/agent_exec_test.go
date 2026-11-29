package daemon

import (
	"bufio"
	"fmt"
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

func TestGuardRejectsWrongContext(t *testing.T) {
	for _, guard := range []ShellGuard{
		{Host: "not-the-expected-host"},
		{User: "not-the-expected-user"},
		{Context: "not-the-expected-context"},
		{Host: "*"},
	} {
		raw, err := exec.Command("bash", "-c", guardedShellFrame("guard", "printf SHOULD_NOT_RUN", guard)).Output()
		if err != nil {
			t.Fatal(err)
		}
		result, ok := parseShellFrame(string(raw), "guard")
		if !ok || !result.GuardRejected || result.ExitCode != 125 || strings.Contains(result.Output, "SHOULD_NOT_RUN") {
			t.Fatalf("guard %+v: %+v", guard, result)
		}
	}
}

func TestGuardAllowsMatchingContext(t *testing.T) {
	// Capture the context and perform the checks in the same Bash process.
	probe := ContextProbe
	wire := shellFrame("probe", probe)
	raw, err := exec.Command("bash", "-c", wire).Output()
	if err != nil {
		t.Fatal(err)
	}
	probed, ok := parseShellFrame(string(raw), "probe")
	if !ok || probed.ExitCode != 0 {
		t.Fatalf("probe: %+v", probed)
	}
	fields := strings.Split(probed.Output, "|")
	if len(fields) != 7 {
		t.Fatalf("invalid token: %q", probed.Output)
	}
	guard := ShellGuard{Host: fields[0], User: fields[1]}
	raw, err = exec.Command("bash", "-c", guardedShellFrame("pass", "printf executed; false", guard)).Output()
	if err != nil {
		t.Fatal(err)
	}
	result, ok := parseShellFrame(string(raw), "pass")
	if !ok || result.GuardRejected || result.ExitCode != 1 || result.Output != "executed" {
		t.Fatalf("guard: %+v", result)
	}
	// A new Bash process must not accept the previous shell's token.
	raw, err = exec.Command("bash", "-c", guardedShellFrame("stale", "printf SHOULD_NOT_RUN", ShellGuard{Context: probed.Output})).Output()
	if err != nil {
		t.Fatal(err)
	}
	result, ok = parseShellFrame(string(raw), "stale")
	if !ok || !result.GuardRejected || result.ExitCode != 125 {
		t.Fatalf("stale guard: %+v", result)
	}
}

func TestGuardAcceptsPinnedShell(t *testing.T) {
	cmd := exec.Command("bash", "--noprofile", "--norc")
	in, err := cmd.StdinPipe()
	if err != nil { t.Fatal(err) }
	out, err := cmd.StdoutPipe()
	if err != nil { t.Fatal(err) }
	if err := cmd.Start(); err != nil { t.Fatal(err) }
	defer func() { in.Close(); cmd.Process.Kill(); cmd.Wait() }()
	reader := bufio.NewReader(out)
	run := func(id, wire string) ShellResult {
		t.Helper()
		if _, err := fmt.Fprint(in, wire); err != nil { t.Fatal(err) }
		begin, err := reader.ReadString(0x1f)
		if err != nil { t.Fatal(err) }
		end, err := reader.ReadString(0x1f)
		if err != nil { t.Fatal(err) }
		result, ok := parseShellFrame(begin+end, id)
		if !ok { t.Fatalf("incomplete frame: %q %q", begin, end) }
		return result
	}
	probe := run("probe", shellFrame("probe", ContextProbe))
	if probe.ExitCode != 0 || probe.Output == "" { t.Fatalf("probe: %+v", probe) }
	guard := ShellGuard{Context: probe.Output}
	first := run("first", guardedShellFrame("first", "cd /; export SHELLI_GUARD=ok", guard))
	if first.GuardRejected || first.ExitCode != 0 { t.Fatalf("first: %+v", first) }
	second := run("second", guardedShellFrame("second", "printf '%s:%s' \"$PWD\" \"$SHELLI_GUARD\"", guard))
	if second.GuardRejected || second.ExitCode != 0 || second.Output != "/:ok" { t.Fatalf("second: %+v", second) }
}
