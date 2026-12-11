package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// DaemonStatus describes the daemon without starting it.
type DaemonStatus struct {
	AuditRotations uint64 `json:"audit_rotations"`
	AuditRequired bool `json:"audit_required"`
	HistoryFailedSessions int `json:"history_failed_sessions"`
	Configuration *DaemonConfiguration `json:"configuration,omitempty"`
	Build *BuildIdentity `json:"build,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	UptimeSeconds int64 `json:"uptime_seconds"`
	ActiveOperations int `json:"active_operations"`
	UncertainSessions int `json:"uncertain_sessions"`
	PendingLauncherCleanup int `json:"pending_launcher_cleanup"`
	Running bool `json:"running"`
	PID int `json:"pid,omitempty"`
	Protocol int `json:"protocol,omitempty"`
	ActiveSessions int `json:"active_sessions"`
	ActiveTasks int `json:"active_tasks"`
	StoppedSessions int `json:"stopped_sessions"`
	Stopping bool `json:"stopping,omitempty"`
	Legacy bool `json:"legacy,omitempty"`
	AuditFailed bool `json:"audit_failed,omitempty"`
}

func daemonAbsent(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}

func (c *Client) DaemonStatus() (DaemonStatus, error) {
	resp, err := c.send(Request{Action:"daemon-status"})
	if daemonAbsent(err) {
		return DaemonStatus{}, nil
	}
	if err != nil {
		return DaemonStatus{}, err
	}
	if !resp.Success {
		if resp.Error != "unknown action" {
			return DaemonStatus{}, fmt.Errorf("%s", resp.Error)
		}
		// Older daemons still support listing sessions.
		sessions, err := c.List()
		if err != nil { return DaemonStatus{}, err }
		status := DaemonStatus{Running:true, Legacy:true}
		for _, session := range sessions {
			if session.State == string(StateRunning) { status.ActiveSessions++ } else { status.StoppedSessions++ }
		}
		return status, nil
	}
	b, err := json.Marshal(resp.Data)
	if err != nil { return DaemonStatus{}, err }
	var status DaemonStatus
	err = json.Unmarshal(b, &status)
	if err == nil && !status.Running {
		err = fmt.Errorf("invalid daemon status response")
	}
	return status, err
}

func (c *Client) StopDaemon(force bool) error {
	resp, err := c.send(Request{Action:"daemon-shutdown", Force:force})
	if daemonAbsent(err) { return nil }
	if err != nil { return err }
	if !resp.Success {
		if resp.Error != "unknown action" { return fmt.Errorf("%s", resp.Error) }
		if !force { return fmt.Errorf("legacy daemon cannot enforce guarded shutdown; use daemon stop --force to upgrade") }
		if err := c.stopLegacyDaemon(); err != nil { return err }
	}
	deadline := time.Now().Add(10*time.Second)
	for time.Now().Before(deadline) {
		status, err := c.DaemonStatus()
		if err == nil && !status.Running { return nil }
		time.Sleep(DaemonPollInterval)
	}
	return fmt.Errorf("daemon shutdown not confirmed; refusing to start replacement")
}
