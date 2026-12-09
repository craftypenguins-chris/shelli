package bulk

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Transfer copies one file with scp or tsh scp as the normal login.
// It does not take a session, sudo, or a container.
type Transfer struct {
	Transport string
	Target    string
	Progress  io.Writer
}

func (t Transfer) Download(ctx context.Context, remote, local string) error {
	if err := t.validate(remote); err != nil {
		return err
	}
	if _, err := os.Lstat(local); err == nil {
		return fmt.Errorf("destination exists; refusing overwrite")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(local), ".shelli-bulk-")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpName)
	if err = t.scp(ctx, t.remoteSpec(remote), tmpName); err != nil {
		return err
	}
	return t.publishLocal(ctx, remote, tmpName, local)
}

func (t Transfer) Upload(ctx context.Context, local, remote string) error {
	if err := t.validate(remote); err != nil {
		return err
	}
	src, err := os.Open(local)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("source must be a regular file")
	}
	sum, err := hashFile(src)
	if err != nil {
		return err
	}
	remoteTmp := filepath.Join(filepath.Dir(remote), ".shelli-bulk-"+randomID())
	if err = t.scp(ctx, local, t.remoteSpec(remoteTmp)); err != nil {
		return err
	}
	got, err := t.remoteSum(ctx, remoteTmp)
	if err != nil || got != sum {
		_ = t.remoteRemove(context.Background(), remoteTmp)
		if err != nil {
			return err
		}
		return fmt.Errorf("INTEGRITY: remote checksum mismatch")
	}
	if err = t.run(ctx, nil, t.sshArgs("ln "+shellQuote(remoteTmp)+" "+shellQuote(remote)+" && rm -f "+shellQuote(remoteTmp))...); err != nil {
		_ = t.remoteRemove(context.Background(), remoteTmp)
		return fmt.Errorf("publish upload (no overwrite): %w", err)
	}
	return nil
}

func (t Transfer) validate(remote string) error {
	switch t.Transport {
	case "ssh", "teleport":
	default:
		return fmt.Errorf("transport must be ssh or teleport")
	}
	if t.Target == "" || strings.ContainsAny(t.Target, " \t\r\n'\"\\") {
		return fmt.Errorf("target must be a host or user@host")
	}
	if remote == "" || remote[0] != '/' || filepath.Clean(remote) != remote || strings.ContainsAny(remote, "\r\n\x00") {
		return fmt.Errorf("remote path must be an absolute canonical path")
	}
	return nil
}

func (t Transfer) publishLocal(ctx context.Context, remote, tmpName, local string) error {
	f, err := os.Open(tmpName)
	if err != nil {
		return err
	}
	sum, err := hashFile(f)
	f.Close()
	if err != nil {
		return err
	}
	got, err := t.remoteSum(ctx, remote)
	if err != nil {
		return err
	}
	if got != sum {
		return fmt.Errorf("INTEGRITY: checksum mismatch")
	}
	if err = os.Link(tmpName, local); err != nil {
		return fmt.Errorf("publish download (no overwrite): %w", err)
	}
	return nil
}

func (t Transfer) remoteSum(ctx context.Context, remote string) (string, error) {
	out, err := t.output(ctx, t.sshArgs("sha256sum -- "+shellQuote(remote))...)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(out))
	if len(fields) < 1 || len(fields[0]) != 64 {
		return "", fmt.Errorf("INTEGRITY: remote checksum missing")
	}
	return fields[0], nil
}

func (t Transfer) remoteRemove(ctx context.Context, remote string) error {
	return t.run(ctx, nil, t.sshArgs("rm -f -- "+shellQuote(remote))...)
}

func (t Transfer) scp(ctx context.Context, from, to string) error {
	return t.run(ctx, t.Progress, t.scpArgs(from, to)...)
}

func (t Transfer) scpArgs(from, to string) []string {
	if t.Transport == "teleport" {
		return []string{"tsh", "scp", from, to}
	}
	return []string{"scp", "-o", "BatchMode=yes", from, to}
}

func (t Transfer) sshArgs(remoteCommand string) []string {
	if t.Transport == "teleport" {
		return []string{"tsh", "ssh", "--no-relogin", "--request-mode=off", t.Target, remoteCommand}
	}
	return []string{"ssh", "-o", "BatchMode=yes", t.Target, remoteCommand}
}

func (t Transfer) remoteSpec(remote string) string {
	return t.Target + ":" + remote
}

func (t Transfer) run(ctx context.Context, progress io.Writer, args ...string) error {
	_, err := t.exec(ctx, progress, args...)
	return err
}

func (t Transfer) output(ctx context.Context, args ...string) ([]byte, error) {
	return t.exec(ctx, nil, args...)
}

func (t Transfer) exec(ctx context.Context, progress io.Writer, args ...string) ([]byte, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("missing command")
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if progress != nil {
		cmd.Stderr = progress
	}
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return stdout.Bytes(), err
}

func hashFile(f io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func randomID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
