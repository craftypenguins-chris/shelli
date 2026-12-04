package daemon

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// The private daemon trusts its own OS identity, not arbitrary local users.
// Same-UID processes and root are outside this isolation boundary.
func checkOwner(info os.FileInfo, path string) (*syscall.Stat_t, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Geteuid()) {
		return nil, fmt.Errorf("unsafe ownership: %s must belong to effective UID %d", path, os.Geteuid())
	}
	return st, nil
}

// Check ancestor permissions after resolving platform-standard parent aliases
// (e.g. /var on macOS). Only root or our own UID may own ancestors, and
// shared writable ancestors must be sticky. The final directory must be
// private and must never be a symlink.
func checkAncestors(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil { return err }
	return checkAncestorPath(abs, 0)
}

func checkAncestorPath(path string, depth int) error {
	if depth > 80 { return fmt.Errorf("too many parent directory links: %s", path) }
	parent := filepath.Dir(path)
	if parent != path {
		if err := checkAncestorPath(parent, depth+1); err != nil { return err }
	}
	info, err := os.Lstat(path)
	if err != nil { return err }
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || (st.Uid != 0 && st.Uid != uint32(os.Geteuid())) {
		return fmt.Errorf("unsafe parent directory ownership: %s", path)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		if err != nil { return err }
		for _, component := range strings.Split(target, string(os.PathSeparator)) {
			if component == ".." { return fmt.Errorf("unsafe parent directory alias: %s", path) }
		}
		if !filepath.IsAbs(target) { target = filepath.Join(parent, target) }
		return checkAncestorPath(filepath.Clean(target), depth+1)
	}
	if !info.IsDir() || (info.Mode().Perm()&0022 != 0 && info.Mode()&os.ModeSticky == 0) {
		return fmt.Errorf("unsafe parent directory: %s", path)
	}
	return nil
}

func validatePrivateDir(path string) error {
	if err := checkAncestors(filepath.Dir(path)); err != nil { return err }
	info, err := os.Lstat(path)
	if err != nil { return err }
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return fmt.Errorf("unsafe private directory %s: expected real directory with mode 0700", path)
	}
	_, err = checkOwner(info, path)
	return err
}

// EnsurePrivateDir never chmods or follows a pre-existing final directory.
func EnsurePrivateDir(path string) error {
	path, err := filepath.Abs(path)
	if err != nil { return err }
	if err := checkAncestors(filepath.Dir(path)); err != nil {
		if !os.IsNotExist(err) { return err }
		if err := EnsurePrivateDir(filepath.Dir(path)); err != nil { return err }
	}
	if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) { return err }
	return validatePrivateDir(path)
}

// OpenPrivateFile validates the opened inode before any truncation or write.
// O_NONBLOCK avoids hanging on a malicious FIFO; O_NOFOLLOW rejects symlinks.
func OpenPrivateFile(path string, flags int) (*os.File, error) {
	path, err := filepath.Abs(path)
	if err != nil { return nil, err }
	if err := checkAncestors(filepath.Dir(path)); err != nil { return nil, err }
	if info, err := os.Lstat(path); err == nil {
		st, err := checkOwner(info, path)
		if err != nil { return nil, err }
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || st.Nlink != 1 {
			return nil, fmt.Errorf("unsafe private file %s: expected single-link regular file with mode 0600",path)
		}
	} else if !os.IsNotExist(err) { return nil, err }
	fd, err := unix.Open(path, (flags &^ os.O_TRUNC)|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0600)
	if err != nil { return nil, &os.PathError{Op:"open", Path:path, Err:err} }
	f := os.NewFile(uintptr(fd), path)
	fail := func(err error) (*os.File,error) { f.Close(); return nil, err }
	info, err := f.Stat()
	if err != nil { return fail(err) }
	st, err := checkOwner(info,path)
	if err != nil { return fail(err) }
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || st.Nlink != 1 {
		return fail(fmt.Errorf("unsafe private file %s: expected single-link regular file with mode 0600",path))
	}
	if flags&os.O_TRUNC != 0 {
		if err := f.Truncate(0); err != nil { return fail(err) }
	}
	return f,nil
}

func validateSocket(path string) error {
	if err := validatePrivateDir(filepath.Dir(path)); err != nil { return err }
	info, err := os.Lstat(path)
	if err != nil { return err }
	if info.Mode()&os.ModeSocket == 0 { return fmt.Errorf("unsafe socket path %s: not a Unix socket",path) }
	_, err = checkOwner(info,path)
	return err
}

// DialPrivateSocket checks the containing directory and socket owner before
// connecting, and checks the kernel's peer credentials before sending data.
// A legacy socket may have mode 0755 inside a private directory; allow this
// for same-user upgrades. New servers explicitly set mode 0600.
func DialPrivateSocket(path string, timeout time.Duration) (net.Conn,error) {
	path, err := filepath.Abs(path)
	if err != nil { return nil, err }
	if err := validateSocket(path); err != nil { return nil,err }
	conn,err := net.DialTimeout("unix",path,timeout)
	if err != nil { return nil,err }
	if err := verifyPeer(conn); err != nil { conn.Close(); return nil,err }
	return conn,nil
}
