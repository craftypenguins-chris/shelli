package daemon

import (
	"errors"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/schovi/shelli/internal/vterm"
)

type ptyHandle struct {
	f         *os.File
	closeOnce sync.Once
}

func (p *ptyHandle) Close() {
	p.closeOnce.Do(func() {
		p.f.Close()
	})
}

func (p *ptyHandle) File() *os.File {
	return p.f
}

type SessionInfo struct {
	Managed *ManagedStatus `json:"managed,omitempty"`
	Name      string `json:"name"`
	PID       int    `json:"pid"`
	Command   string `json:"command"`
	CreatedAt string `json:"created_at"`
	State     string `json:"state"`
	StoppedAt string `json:"stopped_at,omitempty"`
}

type sessionHandle struct {
	streamRecord *streamRecord
	rawCapture *rawProbeCapture
	historyFailed bool
	stopRequested bool
	transportLost bool
	stopReason string
	launcherExitCode *int
	privateMode bool
	privateFrame *frameCapture
	activeTask string
	frames map[string]*frameCapture
	terminalTail string
	managed *managedContext
	agentBusy bool
	agentPoisoned bool
	name      string
	pid       int
	command   string
	state     SessionState
	createdAt time.Time
	stoppedAt *time.Time

	pty    *ptyHandle
	cmd    *exec.Cmd
	done   chan struct{}
	screen *vterm.Screen // non-nil for TUI sessions
}

type Server struct {
	filesystemWriter bool
	configuration *DaemonConfiguration
	build *BuildIdentity
	startedAt time.Time
	tasks map[string]*taskRecord
	mu      sync.Mutex
	handles map[string]*sessionHandle
	stopping bool
	shutdownOnce sync.Once
	auditFile *os.File
	auditFailed bool
	auditRotations uint64

	socketDir string
	storage   OutputStorage
	listener  net.Listener

	stoppedTTL      time.Duration
	cleanupStopChan chan struct{}
}

type ServerOption func(*Server)

func WithStorage(storage OutputStorage) ServerOption {
	return func(s *Server) {
		s.storage = storage
	}
}

func WithStoppedTTL(ttl time.Duration) ServerOption {
	return func(s *Server) {
		s.stoppedTTL = ttl
	}
}

func WithSocketDir(dir string) ServerOption {
	return func(s *Server) {
		s.socketDir = dir
	}
}

// Deprecated: use WithStorage instead
func WithMaxOutputSize(size int) ServerOption {
	return func(s *Server) {
		if mem, ok := s.storage.(*MemoryStorage); ok {
			mem.maxOutputSize = size
		}
	}
}

func RuntimeDir() (string, error) {
	return filepath.Join(os.TempDir(), fmt.Sprintf("shelli-%d", os.Geteuid())), nil
}

func NewServer(opts ...ServerOption) (*Server, error) {
	runtimeDir, err := RuntimeDir()
	if err != nil {
		return nil, err
	}

	s := &Server{
		handles:         make(map[string]*sessionHandle),
		tasks: make(map[string]*taskRecord),
		socketDir:       runtimeDir,
		storage:         NewMemoryStorage(DefaultMaxOutputSize),
		cleanupStopChan: make(chan struct{}),
	}

	for _, opt := range opts {
		opt(s)
	}

	if err := EnsurePrivateDir(s.socketDir); err != nil { return nil, err }
	if err := s.recoverSessions(); err != nil {
		return nil, fmt.Errorf("recover sessions: %w", err)
	}

	return s, nil
}

func (s *Server) recoverSessions() error {
	sessions, err := s.storage.ListSessions()
	if err != nil {
		return err
	}

	for _, name := range sessions {
		if err := ValidateSessionName(name); err != nil { return err }
		meta, err := s.storage.LoadMeta(name)
		if err != nil { return err }
		if meta.Name != name { return fmt.Errorf("session metadata name mismatch: %s", name) }

		if meta.State == StateRunning {
			meta.State = StateStopped
			meta.StopReason = "daemon_restarted"
			now := time.Now()
			meta.StoppedAt = &now
			s.storage.SaveMeta(name, meta)
		}

		s.handles[name] = &sessionHandle{
			managed: recoverManaged(meta),
			name:      meta.Name,
			pid:       meta.PID,
			command:   meta.Command,
			state:     meta.State,
			createdAt: meta.CreatedAt,
			stoppedAt: meta.StoppedAt,
			stopReason: meta.StopReason,
			launcherExitCode: meta.LauncherExitCode,
		}
	}

	return nil
}

func SocketPath() (string, error) {
	runtimeDir, err := RuntimeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(runtimeDir, "shelli.sock"), nil
}

func (s *Server) socketPath() string {
	return filepath.Join(s.socketDir, "shelli.sock")
}

func (s *Server) Start() error {
	sockPath := s.socketPath()
	if err := validatePrivateDir(s.socketDir); err != nil { return err }
	if err := validateSocket(sockPath); err == nil {
		conn, err := DialPrivateSocket(sockPath, time.Second)
		if err == nil { conn.Close(); return fmt.Errorf("daemon already listening") }
		if !daemonAbsent(err) { return err }
		if err := os.Remove(sockPath); err != nil && !os.IsNotExist(err) { return err }
	} else if !os.IsNotExist(err) { return err }

	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	if err := os.Chmod(sockPath, 0600); err != nil { listener.Close(); return err }
	s.mu.Lock()
	if s.stopping { s.mu.Unlock(); listener.Close(); return fmt.Errorf("daemon is shutting down") }
	if err:=s.loadTasksLocked(); err!=nil { s.mu.Unlock(); listener.Close(); return fmt.Errorf("load tasks: %w",err) }
	audit,err:=s.openAudit()
	if err!=nil { s.mu.Unlock(); listener.Close(); return fmt.Errorf("open security audit: %w",err) }
	s.auditFile=audit
	s.listener = listener
	s.startedAt=time.Now()
	s.auditLocked(nil,"daemon_start","success")
	s.mu.Unlock()
	go s.monitorManaged()

	if s.stoppedTTL > 0 {
		go s.runCleanup()
	}

	for {
		conn, err := listener.Accept()
		if err != nil {
			s.mu.Lock()
			isShutdown := s.listener == nil
			s.mu.Unlock()
			if isShutdown {
				return nil
			}
			return err
		}
		go s.handleConn(conn)
	}
}

func (s *Server) runCleanup() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-s.cleanupStopChan:
			return
		case <-ticker.C:
			s.cleanupExpiredSessions()
		}
	}
}

func (s *Server) cleanupExpiredSessions() {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	for name, h := range s.handles {
		if h.state == StateStopped && h.stoppedAt != nil && h.cmd==nil && !h.agentBusy {
			if now.Sub(*h.stoppedAt) > s.stoppedTTL {
				if h.screen != nil {
					h.screen.Close()
				}
				if err:=s.storage.Delete(name); err!=nil { log.Printf("session cleanup failed: %v",err); continue }
				delete(s.handles, name)
			}
		}
	}
}

func (s *Server) Shutdown() {
	s.shutdownOnce.Do(s.shutdown)
}

func (s *Server) shutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.stopping = true
	s.shutdownTasksLocked()
	s.auditLocked(nil,"daemon_shutdown","requested")
	if s.auditFile!=nil { s.auditFile.Close(); s.auditFile=nil }
	close(s.cleanupStopChan)

	for _, h := range s.handles {
		if h.screen != nil {
			h.screen.Close()
		}
		// A stopped record can still own a launcher being reaped. Do
		// not rely on a grace timer surviving daemon process shutdown.
		if h.state==StateStopped && h.cmd!=nil { _=h.cmd.Process.Kill() }
		if h.state == StateRunning {
			if h.done != nil {
				close(h.done)
			}
			if h.pty != nil {
				h.pty.Close()
			}
			if h.cmd != nil {
				h.cmd.Process.Kill()
				// captureOutput owns cmd.Wait; do not race it here.
			}
			h.state = StateStopped
			h.stopReason="daemon_shutdown"
			now := time.Now()
			h.stoppedAt = &now
			s.storage.UpdateMeta(h.name, func(meta *SessionMeta) {
				meta.State = StateStopped
				meta.StoppedAt = &now
				meta.StopReason=h.stopReason
			})
		}
	}

	if s.listener != nil {
		s.listener.Close()
		s.listener = nil
	}
}

type Request struct {
	StreamOperationID string `json:"stream_operation_id,omitempty"`
	StreamCancelAfter *int `json:"stream_cancel_after,omitempty"`
	WriteFS *FSWriteRequest `json:"write_fs,omitempty"`
	Upload []byte `json:"upload_base64,omitempty"`
	ExpectedGeneration int `json:"expected_generation,omitempty"`
	FS *FSRequest `json:"fs,omitempty"`
	ProfileName string `json:"profile_name,omitempty"`
	Profile *ConnectionProfile `json:"profile,omitempty"`
	TaskID string `json:"task_id,omitempty"`
	ReadyTimeout int `json:"ready_timeout,omitempty"`
	ExpectedInstance string `json:"expected_instance,omitempty"`
	PayloadSize int `json:"payload_size,omitempty"`
	InputSequence int64 `json:"input_sequence,omitempty"`
	Offset int64 `json:"offset,omitempty"`
	TTLSeconds int `json:"ttl_seconds,omitempty"`
	IdleSeconds int `json:"idle_seconds,omitempty"`
	FreshAuth bool `json:"fresh_auth,omitempty"`
	Force bool `json:"force,omitempty"`
	ExpectHost string `json:"expect_host,omitempty"`
	ExpectUser string `json:"expect_user,omitempty"`
	ExpectContext string `json:"expect_context,omitempty"`
	Version    int      `json:"version,omitempty"`
	Action     string   `json:"action"`
	Name       string   `json:"name,omitempty"`
	Command    string   `json:"command,omitempty"`
	Input      string   `json:"input,omitempty"`
	Newline    bool     `json:"newline,omitempty"`
	Mode       string   `json:"mode,omitempty"`
	HeadLines  int      `json:"head_lines,omitempty"`
	TailLines  int      `json:"tail_lines,omitempty"`
	Cursor     string   `json:"cursor,omitempty"`
	Pattern    string   `json:"pattern,omitempty"`
	Before     int      `json:"before,omitempty"`
	After      int      `json:"after,omitempty"`
	IgnoreCase bool     `json:"ignore_case,omitempty"`
	StripANSI  bool     `json:"strip_ansi,omitempty"`
	Cols       int      `json:"cols,omitempty"`
	Rows       int      `json:"rows,omitempty"`
	Env        []string `json:"env,omitempty"`
	Cwd        string   `json:"cwd,omitempty"`
	TUIMode    bool     `json:"tui_mode,omitempty"`
	Snapshot    bool `json:"snapshot,omitempty"`
	SettleMs    int  `json:"settle_ms,omitempty"`
	TimeoutSec  int  `json:"timeout_sec,omitempty"`
	IfNotExists bool `json:"if_not_exists,omitempty"`
}

type Response struct {
	Success bool        `json:"success"`
	Error   string      `json:"error,omitempty"`
	Data    interface{} `json:"data,omitempty"`
}

func (s *Server) handleConn(conn net.Conn) {
	defer conn.Close()
	if err := verifyPeer(conn); err != nil { log.Printf("rejected daemon peer: %v", err); return }
	conn.SetReadDeadline(time.Now().Add(ClientDeadline))
	defer func() {
		if r := recover(); r != nil {
			log.Printf("PANIC in handleConn: %v\n%s", r, debug.Stack())
		}
	}()

	dec := json.NewDecoder(conn)
	enc := json.NewEncoder(conn)
	var req Request
	if err := dec.Decode(&req); err != nil {
		_ = enc.Encode(Response{Success: false, Error: err.Error()})
		return
	}
	if req.Action=="filesystem-stream-download" || req.Action=="filesystem-stream-write" {
		conn.SetDeadline(time.Now().Add(time.Duration(max(req.TimeoutSec,1))*time.Second + ClientDeadline))
	}

	if req.Version != ProtocolVersion && req.Version != 0 {
		_ = enc.Encode(Response{
			Success: false,
			Error: fmt.Sprintf("protocol version mismatch: client=%d, daemon=%d. Restart daemon with: shelli daemon restart", req.Version, ProtocolVersion),
		})
		return
	}

	var resp Response
	switch req.Action {
	case "create", "create-managed", "create-managed-readiness", "create-managed-replace", "create-profile", "create-profile-replace":
		resp = s.handleCreate(req)
	case "context-bind", "context-bind-instance":
		resp = s.handleShellExec(req)
	case "context-recover":
		resp = s.handleRecover(req)
	case "context-enter", "context-leave":
		resp = s.handleTransition(req)
	case "context-managed":
		resp = s.handleManagedStatus(req.Name)
	case "list":
		resp = s.handleList()
	case "read":
		resp = s.handleRead(req)
	case "task-list", "task-status", "task-output":
		resp = s.handleTask(req)
	case "machine-probe":
		resp = s.handleMachineProbe(req)
	case "machine-stream-status", "machine-stream-cancel":
		resp = s.handleStreamControl(req)
	case "machine-raw-probe", "machine-stream-probe", "filesystem-stream-readonly":
		resp = s.handleRawProbe(req)
	case "machine-upload-probe":
		resp = s.handleUploadProbe(req)
	case "filesystem-stream-download":
		_ = enc.Encode(s.handleFilesystemDownload(dec, enc, req))
		return
	case "filesystem-readonly":
		resp = s.handleFilesystem(req)
	case "filesystem-write":
		resp = s.handleFilesystemWrite(nil, nil, req)
	case "filesystem-stream-write":
		_ = enc.Encode(s.handleFilesystemWrite(dec, enc, req))
		return
	case "filesystem-grant-write", "filesystem-revoke-write":
		resp = s.handleFilesystemGrant(req)
	case "task-cancel", "task-input":
		resp = s.handleTaskControl(req)
	case "task-start", "task-start-interactive", "shell-exec", "shell-exec-guarded", "task-start-default", "task-start-interactive-default", "shell-exec-default", "shell-exec-guarded-default":
		resp = s.handleShellExec(req)
	case "send":
		resp = s.handleSend(req)
	case "stop", "stop-instance":
		resp = s.handleStop(req)
	case "kill", "kill-instance":
		resp = s.handleKill(req)
	case "search":
		resp = s.handleSearch(req)
	case "info":
		resp = s.handleInfo(req)
	case "clear":
		resp = s.handleClear(req)
	case "resize":
		resp = s.handleResize(req)
	case "size":
		resp = s.handleSize(req)
	case "daemon-status":
		resp = s.handleDaemonStatus()
	case "daemon-shutdown":
		resp = s.prepareShutdown(req.Force)
		_ = enc.Encode(resp)
		if resp.Success {
			s.Shutdown()
		}
		return
	case "ping":
		resp = Response{Success: true, Data: "pong"}
	default:
		resp = Response{Success: false, Error: "unknown action"}
	}

	_ = enc.Encode(resp)
}

// prepareShutdown checks and reserves shutdown under the same lock as create.
func (s *Server) prepareShutdown(force bool) Response {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return Response{Error: "daemon is already shutting down"}
	}
	for _, h := range s.handles {
		if h.state == StateRunning && !force {
			return Response{Error: "active sessions exist; stop them first or use --force"}
		}
	}
	s.stopping = true
	return Response{Success: true}
}

func (s *Server) handleDaemonStatus() Response {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := DaemonStatus{Running: true, PID: os.Getpid(), Protocol: ProtocolVersion, Stopping: s.stopping, AuditFailed:s.auditFailed, Configuration:s.configuration, Build:s.build}
	status.AuditRotations=s.auditRotations
	status.AuditRequired=s.configuration!=nil && s.configuration.Settings.AuditRequired
	if !s.startedAt.IsZero() { at:=s.startedAt; status.StartedAt=&at; status.UptimeSeconds=int64(time.Since(at).Seconds()) }
	for _,t:=range s.tasks { if taskActive(t.status.State) { status.ActiveTasks++ } }
	for _, h := range s.handles {
		if h.agentBusy { status.ActiveOperations++ }
		if h.historyFailed { status.HistoryFailedSessions++ }
		if h.managed!=nil && h.agentPoisoned && h.state==StateRunning { status.UncertainSessions++ }
		if h.cmd!=nil && (h.state==StateStopped || h.transportLost) { status.PendingLauncherCleanup++ }
		if h.state == StateRunning {
			status.ActiveSessions++
		} else {
			status.StoppedSessions++
		}
	}
	return Response{Success: true, Data: status}
}

func (s *Server) handleCreate(req Request) Response {
	var profile *ProfileDefaults
	if req.Action=="create-profile" || req.Action=="create-profile-replace" {
		if req.Profile==nil || req.Command!="" || req.ExpectHost!="" || req.ExpectUser!="" || len(req.Env)>0 || req.Cwd!="" || req.TUIMode || req.IfNotExists || req.ReadyTimeout!=0 { return Response{Error:"profile creation forbids conflicting connection overrides"} }
		d,command,err:=req.Profile.Resolve(req.ProfileName)
		if err!=nil { return Response{Error:err.Error()} }
		profile=&d
		req.Command,req.ExpectHost,req.ExpectUser,req.ReadyTimeout=command,req.Profile.ExpectedHost,req.Profile.ExpectedUser,d.ReadyTimeout
		if req.Action=="create-profile-replace" { req.Action="create-managed-replace" } else { req.Action="create-managed-readiness" }
	} else if req.Profile!=nil || req.ProfileName!="" { return Response{Error:"profile requires profile creation action"} }
	if err := ValidateSessionName(req.Name); err != nil {
		return Response{Success: false, Error: err.Error()}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.stopping {
		return Response{Error: "daemon is shutting down"}
	}

	if req.Action=="create" && s.operationPolicy().RequireGuarded { return s.denyPolicyLocked(nil,"guarded_session_required") }
	var replacing *sessionHandle
	archive:=""
	if h, exists := s.handles[req.Name]; exists {
		if req.IfNotExists && h.state == StateRunning && h.managed == nil && req.Action == "create" {
			return Response{Success: true, Data: map[string]interface{}{
				"name":    h.name,
				"pid":     h.pid,
				"command": h.command,
				"existed": true,
			}}
		}
		if req.Action!="create-managed-replace" { return Response{Success: false, Error: fmt.Sprintf("session %q already exists", req.Name)} }
		if h.managed==nil || h.state!=StateStopped || h.agentBusy || h.cmd!=nil {
			return Response{Error:"replacement requires a stopped, reaped guarded session; wait for launcher cleanup"}
		}
		if req.ExpectedInstance!="" && req.ExpectedInstance!=h.managed.instance { return Response{Error:"replacement instance mismatch"} }
		replacing=h
	} else if req.ExpectedInstance!="" {
		return Response{Error:"expected replacement instance not found"}
	}

	if !s.sessionCapacityLocked() { return s.denyPolicyLocked(nil,"session_capacity") }
	command := req.Command
	var managed *managedContext
	if req.Action == "create-managed" || req.Action == "create-managed-readiness" || req.Action=="create-managed-replace" {
		if req.ReadyTimeout==0 { req.ReadyTimeout=defaultReadyTimeout }
		if req.ReadyTimeout<1 || req.ReadyTimeout>maxReadyTimeout { return Response{Error:"ready timeout must be 1–900 seconds"} }
		if req.ExpectHost == "" || req.ExpectUser == "" || req.TUIMode || req.IfNotExists || strings.ContainsAny(req.ExpectHost+req.ExpectUser, "\x00\r\n|") {
			return Response{Error: "guarded creation requires host/user expectations and forbids --tui and --if-not-exists"}
		}
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil { return Response{Error: err.Error()} }
		instance := hex.EncodeToString(nonce[:])
		managed = &managedContext{profile:profile, instance: instance, expectedHost: req.ExpectHost, expectedUser: req.ExpectUser, prompt: "shelli-ready-"+instance+":"}
		if command == "" { command = "@SHELLI_BASH@" }
		if strings.Count(command, "@SHELLI_BASH@") != 1 { return Response{Error: "guarded --cmd must contain exactly one @SHELLI_BASH@ placeholder"} }
		command = strings.Replace(command, "@SHELLI_BASH@", "env PS1="+managed.prompt+" bash --noprofile --norc -i", 1)
	}
	if command == "" {
		command = os.Getenv("SHELL")
		if command == "" {
			command = "/bin/sh"
		}
	}

	var cmd *exec.Cmd
	if strings.Contains(command, " ") {
		cmd = exec.Command("sh", "-c", command) // #nosec G702 -- executing user-provided commands is the core feature
	} else {
		cmd = exec.Command(command) // #nosec G702 -- executing user-provided commands is the core feature
	}

	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	cmd.Env = append(cmd.Env, req.Env...)

	if req.Cwd != "" {
		cmd.Dir = req.Cwd
	}

	cols := req.Cols
	if cols <= 0 {
		cols = 80
	}
	rows := req.Rows
	if rows <= 0 {
		rows = 24
	}

	if !s.admitAuditLocked(&sessionHandle{name:req.Name,managed:managed},"session_create") { return Response{Error:"required admission audit unavailable"} }
	// Archive before starting a replacement launcher. If archive fails,
	// no new remote connection or command is attempted.
	if replacing!=nil {
		var archiveErr error
		archive,archiveErr=s.archiveStoppedLocked(replacing)
		if archiveErr!=nil { return Response{Error:fmt.Sprintf("archive stopped session: %v; original retained",archiveErr)} }
	}
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return Response{Success: false, Error: fmt.Sprintf("start pty: %v; previous archive: %s", err,archive)}
	}

	now := time.Now()
	if managed!=nil { managed.readyDeadline=now.Add(time.Duration(req.ReadyTimeout)*time.Second) }
	meta := &SessionMeta{
		Name:      req.Name,
		Command:   command,
		PID:       cmd.Process.Pid,
		State:     StateRunning,
		CreatedAt: now,
		ReadPos:   0,
		Cols:      cols,
		Rows:      rows,
		TUIMode:   req.TUIMode,
	}

	if managed != nil {
		meta.Managed = true
		meta.Profile=profile
		meta.InstanceID = managed.instance
		meta.ExpectedHost = managed.expectedHost
		meta.ExpectedUser = managed.expectedUser
	}
	abortLaunch:=func(){ ptmx.Close(); _=cmd.Process.Kill(); go cmd.Wait() }
	if replacing!=nil {
		if err=s.storage.Delete(req.Name); err!=nil { abortLaunch(); return Response{Error:fmt.Sprintf("remove old session: %v; preserved archive %s",err,archive)} }
		delete(s.handles,req.Name)
	}
	if err := s.storage.Create(req.Name, meta); err != nil {
		abortLaunch()
		return Response{Success: false, Error: fmt.Sprintf("create storage: %v; previous archive: %s", err,archive)}
	}

	h := &sessionHandle{
		managed: managed,
		name:      req.Name,
		pid:       cmd.Process.Pid,
		command:   command,
		state:     StateRunning,
		createdAt: now,
		pty:       &ptyHandle{f: ptmx},
		cmd:       cmd,
		done:      make(chan struct{}),
	}
	if req.TUIMode {
		h.screen = vterm.New(cols, rows)
		go h.screen.ReadResponses(ptmx)
	}

	s.handles[req.Name] = h
	s.auditLocked(h,"session_create","success")

	go s.captureOutput(req.Name, h, h.done, h.pty, cmd, h.screen)

	return Response{Success: true, Data: map[string]interface{}{
		"name":       h.name,
		"pid":        h.pid,
		"command":    h.command,
		"created_at": h.createdAt,
		"cols":       cols,
		"rows":       rows,
		"managed":    managed != nil,
		"archive_path": archive,
		"profile": profile,
	}}
}

func (s *Server) captureOutput(name string, h *sessionHandle, done <-chan struct{}, p *ptyHandle, cmd *exec.Cmd, screen *vterm.Screen) {
	storage:=s.storage
	f:=p.File()
	defer func(){
		if r:=recover(); r!=nil { log.Printf("PANIC in captureOutput[%s]",name) }
		// Publish loss before Wait: a launcher can close its terminal and
		// remain alive. No operation may treat that PTY as healthy.
		s.mu.Lock()
		if s.handles[name]==h && h.state==StateRunning {
			h.transportLost=true
			h.stopReason="terminal_closed"
			if h.managed!=nil {
				h.agentPoisoned=true
				h.managed.uncertainReason="transport_lost"
			}
			s.auditLocked(h,"session_transport","closed")
		}
		// Give an exiting launcher a chance to report its natural exit
		// status before escalating. Never signal a recovered numeric PID.
		if s.handles[name]==h && h.state==StateRunning && !h.stopRequested {
			h.stopRequested=true
			proc:=cmd.Process
			go func(){ time.Sleep(KillGracePeriod); _=proc.Kill() }()
		}
		s.mu.Unlock()
		p.Close()
		_ = cmd.Wait()
		var code *int
		if cmd.ProcessState!=nil && cmd.ProcessState.ExitCode()>=0 { v:=cmd.ProcessState.ExitCode(); code=&v }
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.handles[name]!=h { return }
		h.pty=nil
		h.cmd=nil
		h.done=nil
		h.launcherExitCode=code
		if h.state!=StateStopped {
			h.state=StateStopped
			now:=time.Now()
			h.stoppedAt=&now
			h.stopReason="launcher_exited"
			if h.managed!=nil && h.managed.token=="" && startupHint(h.terminalTail)!="" {
				h.stopReason="startup_connection_or_authentication_ended"
			}
		}
		s.storage.UpdateMeta(name,func(meta *SessionMeta){
			meta.State=StateStopped
			meta.StoppedAt=h.stoppedAt
			meta.StopReason=h.stopReason
			meta.LauncherExitCode=code
		})
	}()

	buf := make([]byte, ReadBufferSize)
	for {
		select {
		case <-done:
			return
		default:
		}

		f.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		n, err := f.Read(buf)
		if n > 0 {
			data := buf[:n]
			if screen != nil {
				screen.Write(data)
			} else {
				s.mu.Lock()
				if s.handles[name] == h {
					// Check the deadline before accepting a newly arrived prompt.
					s.refreshReadinessLocked(h,time.Now())
					if h.privateMode {
						if h.rawCapture!=nil {
							// Binary protocol bytes must never be interpreted as
							// shell prompts, child-exit markers or history.
							if tail:=h.rawCapture.feed(data); len(tail)>0 {
								h.observeTerminalTail(tail)
								s.observeManagedOutput(h,tail)
							}
						} else {
							h.observePrivate(data)
							s.observeManagedOutput(h,data)
						}
					} else {
						h.observeFrames(data)
						s.observeManagedOutput(h,data)
						if err:=storage.Append(name,data); err!=nil { h.historyFailed=true; log.Printf("terminal history append failed: %v",err) }
					}
				}
				s.mu.Unlock()
			}
		}
		if err != nil && !isTimeout(err) {
			return
		}
	}
}

func isTimeout(err error) bool {
	// A bounded control write may briefly put the PTY in nonblocking mode.
	if errors.Is(err,syscall.EAGAIN) { return true }
	if netErr, ok := err.(interface{ Timeout() bool }); ok {
		return netErr.Timeout()
	}
	return false
}

func (s *Server) handleList() Response {
	s.mu.Lock()
	defer s.mu.Unlock()

	result := make([]SessionInfo, 0, len(s.handles))
	for _, h := range s.handles {
		s.refreshManagedLocked(h,time.Now())
		info := SessionInfo{
			Managed: managedStatus(h),
			Name:      h.name,
			PID:       h.pid,
			Command:   h.command,
			CreatedAt: h.createdAt.Format(time.RFC3339),
			State:     string(h.state),
		}
		if h.stoppedAt != nil {
			info.StoppedAt = h.stoppedAt.Format(time.RFC3339)
		}
		result = append(result, info)
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].CreatedAt < result[j].CreatedAt
	})

	return Response{Success: true, Data: result}
}

func (s *Server) handleRead(req Request) Response {
	if req.Snapshot {
		return s.handleSnapshot(req)
	}

	s.mu.Lock()
	h, exists := s.handles[req.Name]
	if !exists {
		s.mu.Unlock()
		return Response{Success: false, Error: fmt.Sprintf("session %q not found", req.Name)}
	}
	sessState := h.state
	screen := h.screen
	storage := s.storage
	if screen != nil {
		s.mu.Unlock()
		return s.handleReadTUI(req, h, screen)
	}
	// Keep the session identity stable through the storage transaction.
	defer s.mu.Unlock()

	mode := req.Mode
	if mode == "" {
		mode = ReadModeNew
	}

	var result string
	var totalLen int64
	var dropped int64

	switch mode {
	case ReadModeNew:
		chunk,err:=storage.ReadNew(req.Name,req.Cursor)
		if err!=nil { return Response{Error:fmt.Sprintf("read cursor: %v",err)} }
		result,totalLen,dropped=string(chunk.Data),chunk.Position,chunk.DroppedBytes
	default:
		output, err := storage.ReadAll(req.Name)
		if err != nil {
			return Response{Success: false, Error: fmt.Sprintf("read output: %v", err)}
		}
		result = string(output)
		totalLen = int64(len(output))
		meta,err:=storage.LoadMeta(req.Name)
		if err!=nil { return Response{Error:fmt.Sprintf("load history metadata: %v",err)} }
		dropped=meta.OutputDropped
	}

	if req.HeadLines > 0 || req.TailLines > 0 {
		result = LimitLines(result, req.HeadLines, req.TailLines)
	}

	return Response{Success: true, Data: map[string]interface{}{
		"output":   result,
		"position": totalLen,
		"dropped_bytes": dropped,
		"state":    sessState,
	}}
}

func (s *Server) handleReadTUI(req Request, h *sessionHandle, screen *vterm.Screen) Response {
	meta, err := s.storage.LoadMeta(req.Name)
	if err != nil {
		return Response{Success: false, Error: fmt.Sprintf("load meta: %v", err)}
	}

	mode := req.Mode
	if mode == "" {
		mode = ReadModeNew
	}

	var result string
	currentVersion := int64(screen.Version()) // #nosec G115 -- version counter won't reach int64 max

	switch mode {
	case ReadModeNew:
		readPos := meta.ReadPos
		if req.Cursor != "" {
			if meta.Cursors == nil {
				readPos = 0
			} else {
				readPos = meta.Cursors[req.Cursor]
			}
		}

		if readPos >= currentVersion {
			result = ""
		} else {
			result = screen.Render()
		}

		s.storage.UpdateMeta(req.Name, func(m *SessionMeta) {
			if req.Cursor != "" {
				if m.Cursors == nil {
					m.Cursors = make(map[string]int64)
				}
				m.Cursors[req.Cursor] = currentVersion
			} else {
				m.ReadPos = currentVersion
			}
		})
	default:
		result = screen.Render()
	}

	if req.HeadLines > 0 || req.TailLines > 0 {
		result = LimitLines(result, req.HeadLines, req.TailLines)
	}

	return Response{Success: true, Data: map[string]interface{}{
		"output":   result,
		"position": currentVersion,
		"state":    h.state,
	}}
}

func LimitLines(output string, head, tail int) string {
	if output == "" {
		return ""
	}

	lines := strings.Split(output, "\n")

	if head > 0 {
		if head >= len(lines) {
			return output
		}
		return strings.Join(lines[:head], "\n")
	}

	if tail > 0 {
		if tail >= len(lines) {
			return output
		}
		return strings.Join(lines[len(lines)-tail:], "\n")
	}

	return output
}

func (s *Server) handleSnapshot(req Request) Response {
	s.mu.Lock()
	h, exists := s.handles[req.Name]
	if !exists {
		s.mu.Unlock()
		return Response{Success: false, Error: fmt.Sprintf("session %q not found", req.Name)}
	}
	if h.state != StateRunning {
		s.mu.Unlock()
		return Response{Success: false, Error: fmt.Sprintf("session %q is not running (snapshot requires a running TUI session)", req.Name)}
	}
	if h.screen == nil {
		s.mu.Unlock()
		return Response{Success: false, Error: fmt.Sprintf("session %q is not in TUI mode (snapshot requires --tui)", req.Name)}
	}
	if h.pty == nil {
		s.mu.Unlock()
		return Response{Success: false, Error: fmt.Sprintf("session %q PTY not available", req.Name)}
	}
	ptmx := h.pty.File()
	cmd := h.cmd
	screen := h.screen
	storage := s.storage
	s.mu.Unlock()

	meta, err := storage.LoadMeta(req.Name)
	if err != nil {
		return Response{Success: false, Error: fmt.Sprintf("load meta: %v", err)}
	}

	if screen.Version() == 0 {
		coldDeadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(coldDeadline) {
			time.Sleep(SnapshotPollInterval)
			if screen.Version() > 0 {
				break
			}
		}
	}

	tempCols := clampUint16(meta.Cols + 1)
	tempRows := clampUint16(meta.Rows + 1)
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: tempCols, Rows: tempRows}); err != nil {
		return Response{Success: false, Error: fmt.Sprintf("temporary resize for snapshot: %v", err)}
	}
	screen.Resize(int(tempCols), int(tempRows))
	if cmd != nil && cmd.Process != nil {
		cmd.Process.Signal(syscall.SIGWINCH)
	}
	time.Sleep(SnapshotResizePause)

	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: clampUint16(meta.Cols), Rows: clampUint16(meta.Rows)}); err != nil {
		return Response{Success: false, Error: fmt.Sprintf("resize for snapshot: %v", err)}
	}
	screen.Resize(meta.Cols, meta.Rows)
	if cmd != nil && cmd.Process != nil {
		cmd.Process.Signal(syscall.SIGWINCH)
	}

	settleMs := req.SettleMs
	if settleMs <= 0 {
		settleMs = DefaultSnapshotSettleMs
	}
	settleDuration := time.Duration(settleMs) * time.Millisecond

	timeoutSec := req.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 10
	}
	maxTimeout := ClientDeadline - 5*time.Second
	timeout := time.Duration(timeoutSec) * time.Second
	if timeout > maxTimeout {
		timeout = maxTimeout
	}
	deadline := time.Now().Add(timeout)

	lastVersion := screen.Version()
	lastChangeTime := time.Now()
	for time.Now().Before(deadline) {
		time.Sleep(SnapshotPollInterval)
		v := screen.Version()
		if v != lastVersion {
			lastVersion = v
			lastChangeTime = time.Now()
			continue
		}
		if v > 0 && time.Since(lastChangeTime) >= settleDuration {
			break
		}
	}

	result := screen.String()

	if len(result) == 0 && time.Now().Before(deadline) {
		if cmd != nil && cmd.Process != nil {
			cmd.Process.Signal(syscall.SIGWINCH)
		}
		lastVersion = screen.Version()
		lastChangeTime = time.Now()
		retrySettle := settleDuration * 2
		for time.Now().Before(deadline) {
			time.Sleep(SnapshotPollInterval)
			v := screen.Version()
			if v != lastVersion {
				lastVersion = v
				lastChangeTime = time.Now()
				continue
			}
			if v > 0 && time.Since(lastChangeTime) >= retrySettle {
				break
			}
		}
		result = screen.String()
	}

	if req.HeadLines > 0 || req.TailLines > 0 {
		result = LimitLines(result, req.HeadLines, req.TailLines)
	}

	return Response{Success: true, Data: map[string]interface{}{
		"output":   result,
		"position": int64(screen.Version()), // #nosec G115 -- version counter won't reach int64 max
		"state":    h.state,
	}}
}

func (s *Server) handleSend(req Request) Response {
	s.mu.Lock()
	h, ok := s.handles[req.Name]
	if !ok {
		s.mu.Unlock()
		return Response{Success: false, Error: fmt.Sprintf("session %q not found", req.Name)}
	}
	if h.state != StateRunning {
		s.mu.Unlock()
		return Response{Success: false, Error: fmt.Sprintf("session %q is stopped", req.Name)}
	}
	if h.managed==nil && s.operationPolicy().RequireGuarded { resp:=s.denyPolicyLocked(h,"guarded_session_required"); s.mu.Unlock(); return resp }
	if h.managed != nil {
		s.auditLocked(h,"raw_input","denied")
		s.mu.Unlock()
		return Response{Error: "raw input and legacy exec are disabled for guarded sessions"}
	}
	if h.agentBusy {
		s.mu.Unlock()
		return Response{Error: "framed command active; raw input is disabled"}
	}
	p := h.pty
	defer s.mu.Unlock()

	if p == nil {
		return Response{Success: false, Error: fmt.Sprintf("session %q not running", req.Name)}
	}

	if !s.admitAuditLocked(h,"raw_input") { return Response{Error:"required admission audit unavailable"} }
	data := req.Input
	if req.Newline {
		data += "\n"
	}

	if _, err := p.File().WriteString(data); err != nil {
		return Response{Success: false, Error: err.Error()}
	}

	return Response{Success: true}
}

func (s *Server) handleStop(req Request) Response {
	s.mu.Lock()
	defer s.mu.Unlock()
	h:=s.handles[req.Name]
	if h==nil { return Response{Error:fmt.Sprintf("session %q not found",req.Name)} }
	if req.Action=="stop-instance" && (h.managed==nil || req.ExpectedInstance=="" || req.ExpectedInstance!=h.managed.instance) { return Response{Error:"session instance mismatch"} }
	if h.managed!=nil && h.agentBusy { return Response{Error:"guarded operation active; wait for completion before stopping"} }
	if h.state==StateStopped { return Response{Success:true,Data:"already stopped"} }
	if err:=s.stopSessionLocked(h,"operator_stopped"); err!=nil { return Response{Error:fmt.Sprintf("stop requested; metadata update failed: %v",err)} }
	return Response{Success:true}
}

func (s *Server) handleKill(req Request) Response {
	s.mu.Lock()
	defer s.mu.Unlock()
	h:=s.handles[req.Name]
	if h==nil { return Response{Error:fmt.Sprintf("session %q not found",req.Name)} }
	if req.Action=="kill-instance" && (h.managed==nil || req.ExpectedInstance=="" || req.ExpectedInstance!=h.managed.instance) { return Response{Error:"session instance mismatch"} }
	if h.managed!=nil && h.agentBusy { return Response{Error:"guarded operation active; wait for completion before killing"} }
	if h.state==StateRunning {
		if err:=s.stopSessionLocked(h,"operator_killed"); err!=nil { return Response{Error:fmt.Sprintf("stop requested; metadata update failed: %v",err)} }
	}
	if h.screen!=nil { h.screen.Close() }
	if err:=s.storage.Delete(req.Name); err!=nil { return Response{Error:fmt.Sprintf("delete session: %v",err)} }
	delete(s.handles,req.Name)
	return Response{Success:true}
}

func (s *Server) handleSize(req Request) Response {
	s.mu.Lock()
	h, exists := s.handles[req.Name]
	if !exists {
		s.mu.Unlock()
		return Response{Success: false, Error: fmt.Sprintf("session %q not found", req.Name)}
	}
	if h.screen != nil {
		version := h.screen.Version()
		s.mu.Unlock()
		return Response{Success: true, Data: map[string]interface{}{"size": version}}
	}
	storage := s.storage
	s.mu.Unlock()

	size, err := storage.Size(req.Name)
	if err != nil {
		return Response{Success: false, Error: fmt.Sprintf("get size: %v", err)}
	}
	return Response{Success: true, Data: map[string]interface{}{"size": size}}
}

func (s *Server) handleSearch(req Request) Response {
	if req.Before < 0 || req.After < 0 {
		return Response{Success: false, Error: "before and after must be non-negative"}
	}

	s.mu.Lock()
	h, exists := s.handles[req.Name]
	if !exists {
		s.mu.Unlock()
		return Response{Success: false, Error: fmt.Sprintf("session %q not found", req.Name)}
	}
	screen := h.screen
	storage := s.storage
	s.mu.Unlock()

	var output string
	if screen != nil {
		if req.StripANSI {
			output = screen.String()
		} else {
			output = screen.Render()
		}
	} else {
		outputBytes, err := storage.ReadAll(req.Name)
		if err != nil {
			return Response{Success: false, Error: fmt.Sprintf("read output: %v", err)}
		}
		output = string(outputBytes)
		if req.StripANSI {
			output = vterm.StripDefault(output)
		}
	}

	patternStr := req.Pattern
	if req.IgnoreCase {
		patternStr = "(?i)" + patternStr
	}

	re, err := regexp.Compile(patternStr)
	if err != nil {
		return Response{Success: false, Error: fmt.Sprintf("invalid pattern: %v", err)}
	}

	lines := strings.Split(output, "\n")
	var matches []map[string]interface{}

	for i, line := range lines {
		if re.MatchString(line) {
			beforeStart := max(0, i-req.Before)
			afterEnd := min(len(lines), i+req.After+1)

			beforeLines := make([]string, 0, i-beforeStart)
			for j := beforeStart; j < i; j++ {
				beforeLines = append(beforeLines, lines[j])
			}

			afterLines := make([]string, 0, afterEnd-i-1)
			for j := i + 1; j < afterEnd; j++ {
				afterLines = append(afterLines, lines[j])
			}

			matches = append(matches, map[string]interface{}{
				"line_number": i + 1,
				"line":        line,
				"before":      beforeLines,
				"after":       afterLines,
			})
		}
	}

	return Response{Success: true, Data: map[string]interface{}{
		"matches":       matches,
		"total_matches": len(matches),
	}}
}

func (s *Server) handleInfo(req Request) Response {
	s.mu.Lock()
	h, exists := s.handles[req.Name]
	if !exists {
		s.mu.Unlock()
		return Response{Success: false, Error: fmt.Sprintf("session %q not found", req.Name)}
	}
	storage := s.storage
	s.mu.Unlock()

	meta, err := storage.LoadMeta(req.Name)
	if err != nil {
		return Response{Success: false, Error: fmt.Sprintf("load meta: %v", err)}
	}

	size, err := storage.Size(req.Name)
	if err != nil {
		return Response{Success: false, Error: fmt.Sprintf("get size: %v", err)}
	}

	result := map[string]interface{}{
		"name":           h.name,
		"state":          string(h.state),
		"pid":            h.pid,
		"command":        h.command,
		"created_at":     h.createdAt.Format(time.RFC3339),
		"bytes_buffered": size,
		"output_dropped": meta.OutputDropped,
		"read_position":  meta.ReadPos,
		"cols":           meta.Cols,
		"rows":           meta.Rows,
		"tui_mode":       meta.TUIMode,
	}

	if h.stoppedAt != nil {
		result["stopped_at"] = h.stoppedAt.Format(time.RFC3339)
	}

	if h.state == StateRunning {
		result["uptime_seconds"] = time.Since(h.createdAt).Seconds()
	}

	if len(meta.Cursors) > 0 {
		result["cursors"] = meta.Cursors
	}

	return Response{Success: true, Data: result}
}

func (s *Server) handleClear(req Request) Response {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, exists := s.handles[req.Name]
	if !exists {
		return Response{Success: false, Error: fmt.Sprintf("session %q not found", req.Name)}
	}
	if h.agentBusy || (h.managed != nil && h.state == StateRunning) { return Response{Error: "cannot clear an active framed or guarded session"} }
	storage := s.storage

	if err := storage.Clear(req.Name); err != nil {
		return Response{Success: false, Error: fmt.Sprintf("clear: %v", err)}
	}

	return Response{Success: true}
}

func (s *Server) handleResize(req Request) Response {
	if req.Cols <= 0 && req.Rows <= 0 {
		return Response{Success: false, Error: "at least one of cols or rows is required"}
	}

	s.mu.Lock()
	h, exists := s.handles[req.Name]
	if !exists {
		s.mu.Unlock()
		return Response{Success: false, Error: fmt.Sprintf("session %q not found", req.Name)}
	}

	if h.state != StateRunning {
		s.mu.Unlock()
		return Response{Success: false, Error: fmt.Sprintf("session %q is stopped", req.Name)}
	}

	if h.managed != nil {
		s.mu.Unlock()
		return Response{Error: "resize is not supported in guarded sessions yet"}
	}
	p := h.pty
	if p == nil {
		s.mu.Unlock()
		return Response{Success: false, Error: fmt.Sprintf("session %q not running", req.Name)}
	}
	storage := s.storage
	s.mu.Unlock()

	meta, err := storage.LoadMeta(req.Name)
	if err != nil {
		return Response{Success: false, Error: fmt.Sprintf("load meta: %v", err)}
	}

	cols := req.Cols
	rows := req.Rows
	if cols <= 0 {
		cols = meta.Cols
	}
	if rows <= 0 {
		rows = meta.Rows
	}

	if err := pty.Setsize(p.File(), &pty.Winsize{Cols: clampUint16(cols), Rows: clampUint16(rows)}); err != nil {
		return Response{Success: false, Error: fmt.Sprintf("resize: %v", err)}
	}

	s.mu.Lock()
	if h.screen != nil {
		h.screen.Resize(cols, rows)
	}
	if h.cmd != nil && h.cmd.Process != nil {
		h.cmd.Process.Signal(syscall.SIGWINCH)
	}
	s.mu.Unlock()

	if err := storage.UpdateMeta(req.Name, func(m *SessionMeta) {
		m.Cols = cols
		m.Rows = rows
	}); err != nil {
		return Response{Success: false, Error: fmt.Sprintf("save meta: %v", err)}
	}

	return Response{Success: true, Data: map[string]interface{}{
		"cols": cols,
		"rows": rows,
	}}
}

func clampUint16(v int) uint16 {
	if v < 0 {
		return 0
	}
	if v > 65535 {
		return 65535
	}
	return uint16(v)
}
