//go:build !linux

package daemon

import "fmt"

func MountReadOnly(client *Client, session, remote, localDir string, guard ShellGuard, instance string, generation int) (ReadOnlyMount, error) {
	return nil, fmt.Errorf("read-only mounts require Linux FUSE")
}
