package daemon

import (
	"strings"
	"testing"
)

func TestDaemonLifecycleControls(t *testing.T) {
	client, cleanup := setupTestServer(t)
	defer cleanup()

	status, err := client.DaemonStatus()
	if err != nil || !status.Running || status.PID <= 0 || status.ActiveSessions != 0 || status.Legacy {
		t.Fatalf("initial status: %+v, %v", status, err)
	}
	if _, err := client.Create("lifecycle-test", CreateOptions{Command:"sh"}); err != nil {
		t.Fatal(err)
	}
	status, err = client.DaemonStatus()
	if err != nil || status.ActiveSessions != 1 {
		t.Fatalf("active status: %+v, %v", status, err)
	}
	if err := client.StopDaemon(false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected protected stop, got %v", err)
	}
	if !client.Ping() { t.Fatal("refused stop disconnected daemon") }
	if err := client.StopDaemon(true); err != nil { t.Fatal(err) }
	status, err = client.DaemonStatus()
	if err != nil || status.Running {
		t.Fatalf("stopped status: %+v, %v", status, err)
	}
	if err := client.StopDaemon(false); err != nil { t.Fatalf("idempotent stop: %v", err) }
	if client.Ping() { t.Fatal("status or stop unexpectedly started daemon") }
}

func TestDaemonShutdownReservation(t *testing.T) {
	s, err := NewServer(WithStorage(NewMemoryStorage(1024)), WithSocketDir(privateTestDir(t)))
	if err != nil { t.Fatal(err) }
	defer s.Shutdown()
	if resp := s.prepareShutdown(false); !resp.Success { t.Fatalf("prepare: %+v", resp) }
	if resp := s.handleCreate(Request{Name:"late", Command:"sh"}); resp.Success {
		t.Fatal("create succeeded during shutdown")
	}
	if resp := s.prepareShutdown(true); resp.Success {
		t.Fatal("duplicate shutdown reservation succeeded")
	}
}
