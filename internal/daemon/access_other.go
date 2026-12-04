//go:build !linux

package daemon

import "net"

// Other Unix platforms retain private-directory isolation. Kernel peer
// verification is currently implemented on Linux only.
func verifyPeer(conn net.Conn) error { return nil }
