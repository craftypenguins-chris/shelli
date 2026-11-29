//go:build !linux

package daemon

import "fmt"

func (c *Client) stopLegacyDaemon() error {
	return fmt.Errorf("legacy daemon must be stopped manually once before upgrading")
}
