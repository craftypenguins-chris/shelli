package daemon

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"time"

	"github.com/schovi/shelli/internal/wait"
)

type Client struct {
	customSocketPath string
}

func NewClient() *Client {
	return &Client{}
}

func NewClientWithSocketPath(path string) *Client {
	return &Client{customSocketPath: path}
}

func (c *Client) EnsureDaemon() error {
	resp, err := c.send(Request{Action:"ping"})
	if err == nil {
		if resp.Success { return nil }
		return fmt.Errorf("daemon ping: %s", resp.Error)
	}
	if !daemonAbsent(err) { return err }
	if c.customSocketPath != "" { return err }
	cfg,err:=LoadDaemonConfiguration()
	if err!=nil { return fmt.Errorf("daemon configuration: %w",err) }
	if err=cfg.CheckPaths(); err!=nil { return fmt.Errorf("daemon configuration paths: %w",err) }

	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("get executable path: %w", err)
	}

	cmd := exec.Command(exePath, "daemon")
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.Stdin = nil

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start daemon: %w", err)
	}

	deadline := time.Now().Add(DaemonStartTimeout)
	for time.Now().Before(deadline) {
		time.Sleep(DaemonPollInterval)
		resp, err := c.send(Request{Action:"ping"})
		if err == nil && resp.Success { return nil }
		if err != nil && !daemonAbsent(err) { return err }
	}

	return fmt.Errorf("daemon failed to start within %s; run shelli daemon in foreground for diagnostics", DaemonStartTimeout)
}

func (c *Client) Ping() bool {
	resp, err := c.send(Request{Action: "ping"})
	return err == nil && resp.Success
}

type CreateOptions struct {
	ProfileName string
	Profile *ConnectionProfile
	ReplaceStopped bool
	ExpectedInstance string
	ReadyTimeout int
	Guarded bool
	ExpectHost string
	ExpectUser string
	Command     string
	Env         []string
	Cwd         string
	Cols        int
	Rows        int
	TUIMode     bool
	IfNotExists bool
}

func (c *Client) Create(name string, opts CreateOptions) (map[string]interface{}, error) {
	if err := ValidateSessionName(name); err != nil {
		return nil, err
	}

	action := "create"
	if opts.Profile!=nil {
		if !opts.Guarded || opts.Command!="" || opts.ExpectHost!="" || opts.ExpectUser!="" || len(opts.Env)>0 || opts.Cwd!="" || opts.ReadyTimeout!=0 || opts.TUIMode || opts.IfNotExists { return nil,fmt.Errorf("profile creation forbids conflicting overrides") }
		if _,_,err:=opts.Profile.Resolve(opts.ProfileName); err!=nil { return nil,err }
	} else if opts.ProfileName!="" { return nil,fmt.Errorf("profile definition required") }
	if opts.ReadyTimeout!=0 && (!opts.Guarded || opts.ReadyTimeout<1 || opts.ReadyTimeout>maxReadyTimeout) { return nil,fmt.Errorf("ready timeout requires guarded creation and 1–900 seconds") }
	if opts.Guarded { action = "create-managed"; if opts.ReadyTimeout!=0 { action="create-managed-readiness" } } else if opts.ExpectHost != "" || opts.ExpectUser != "" { return nil, fmt.Errorf("identity expectations require guarded creation") }
	if opts.ReplaceStopped {
		if !opts.Guarded || opts.IfNotExists { return nil,fmt.Errorf("replacement requires guarded creation without if-not-exists") }
		action="create-managed-replace"
	} else if opts.ExpectedInstance!="" { return nil,fmt.Errorf("expected instance requires replacement") }
	if opts.Profile!=nil { action="create-profile"; if opts.ReplaceStopped { action="create-profile-replace" } }
	resp, err := c.send(Request{
		Action:      action,
		ProfileName:opts.ProfileName,
		Profile:opts.Profile,
		ExpectedInstance: opts.ExpectedInstance,
		ReadyTimeout: opts.ReadyTimeout,
		ExpectHost: opts.ExpectHost,
		ExpectUser: opts.ExpectUser,
		Name:        name,
		Command:     opts.Command,
		Env:         opts.Env,
		Cwd:         opts.Cwd,
		Cols:        opts.Cols,
		Rows:        opts.Rows,
		TUIMode:     opts.TUIMode,
		IfNotExists: opts.IfNotExists,
	})
	if err != nil {
		return nil, err
	}
	if !resp.Success {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return extractMapData(resp)
}

func (c *Client) List() ([]SessionInfo, error) {
	resp, err := c.send(Request{Action: "list"})
	if err != nil {
		return nil, err
	}
	if !resp.Success {
		return nil, fmt.Errorf("%s", resp.Error)
	}

	data, err := json.Marshal(resp.Data)
	if err != nil {
		return nil, fmt.Errorf("marshal response: %w", err)
	}
	var sessions []SessionInfo
	if err := json.Unmarshal(data, &sessions); err != nil {
		return nil, fmt.Errorf("unmarshal sessions: %w", err)
	}
	return sessions, nil
}

func (c *Client) Read(name, mode string, headLines, tailLines int) (string, int, error) {
	return c.ReadWithCursor(name,mode,"",headLines,tailLines)
}

func (c *Client) Snapshot(name string, settleMs, timeoutSec, headLines, tailLines int) (string, int, error) {
	resp, err := c.send(Request{
		Action:     "read",
		Name:       name,
		Snapshot:   true,
		SettleMs:   settleMs,
		TimeoutSec: timeoutSec,
		HeadLines:  headLines,
		TailLines:  tailLines,
	})
	if err != nil {
		return "", 0, err
	}
	if !resp.Success {
		return "", 0, fmt.Errorf("%s", resp.Error)
	}

	data, err := extractMapData(resp)
	if err != nil {
		return "", 0, err
	}

	output, ok := data["output"].(string)
	if !ok {
		return "", 0, fmt.Errorf("missing or invalid output field")
	}
	posFloat, ok := data["position"].(float64)
	if !ok {
		return "", 0, fmt.Errorf("missing or invalid position field")
	}
	return output, int(posFloat), nil
}

func (c *Client) Send(name, input string, newline bool) error {
	resp, err := c.send(Request{
		Action:  "send",
		Name:    name,
		Input:   input,
		Newline: newline,
	})
	if err != nil {
		return err
	}
	if !resp.Success {
		return fmt.Errorf("%s", resp.Error)
	}
	return nil
}

func (c *Client) Stop(name string) error {
	resp, err := c.send(Request{
		Action: "stop",
		Name:   name,
	})
	if err != nil {
		return err
	}
	if !resp.Success {
		return fmt.Errorf("%s", resp.Error)
	}
	return nil
}

func (c *Client) Kill(name string) error {
	resp, err := c.send(Request{
		Action: "kill",
		Name:   name,
	})
	if err != nil {
		return err
	}
	if !resp.Success {
		return fmt.Errorf("%s", resp.Error)
	}
	return nil
}

type SearchRequest struct {
	Name       string
	Pattern    string
	Before     int
	After      int
	IgnoreCase bool
	StripANSI  bool
}

type SearchMatch struct {
	LineNumber int      `json:"line_number"`
	Line       string   `json:"line"`
	Before     []string `json:"before"`
	After      []string `json:"after"`
}

type SearchResponse struct {
	Matches      []SearchMatch `json:"matches"`
	TotalMatches int           `json:"total_matches"`
}

type InfoResponse struct {
	Name          string           `json:"name"`
	State         string           `json:"state"`
	PID           int              `json:"pid"`
	Command       string           `json:"command"`
	CreatedAt     string           `json:"created_at"`
	StoppedAt     string           `json:"stopped_at,omitempty"`
	BytesBuffered int64            `json:"bytes_buffered"`
	OutputDropped int64 `json:"output_dropped,omitempty"`
	ReadPosition  int64            `json:"read_position"`
	Cols          int              `json:"cols"`
	Rows          int              `json:"rows"`
	TUIMode       bool             `json:"tui_mode,omitempty"`
	Uptime        float64          `json:"uptime_seconds,omitempty"`
	Cursors       map[string]int64 `json:"cursors,omitempty"`
}

func (c *Client) Clear(name string) error {
	resp, err := c.send(Request{
		Action: "clear",
		Name:   name,
	})
	if err != nil {
		return err
	}
	if !resp.Success {
		return fmt.Errorf("%s", resp.Error)
	}
	return nil
}

func (c *Client) Resize(name string, cols, rows int) error {
	resp, err := c.send(Request{
		Action: "resize",
		Name:   name,
		Cols:   cols,
		Rows:   rows,
	})
	if err != nil {
		return err
	}
	if !resp.Success {
		return fmt.Errorf("%s", resp.Error)
	}
	return nil
}

func (c *Client) Info(name string) (*InfoResponse, error) {
	resp, err := c.send(Request{
		Action: "info",
		Name:   name,
	})
	if err != nil {
		return nil, err
	}
	if !resp.Success {
		return nil, fmt.Errorf("%s", resp.Error)
	}

	data, _ := json.Marshal(resp.Data)
	var result InfoResponse
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	return &result, nil
}

func (c *Client) Search(req SearchRequest) (*SearchResponse, error) {
	resp, err := c.send(Request{
		Action:     "search",
		Name:       req.Name,
		Pattern:    req.Pattern,
		Before:     req.Before,
		After:      req.After,
		IgnoreCase: req.IgnoreCase,
		StripANSI:  req.StripANSI,
	})
	if err != nil {
		return nil, err
	}
	if !resp.Success {
		return nil, fmt.Errorf("%s", resp.Error)
	}

	data, _ := json.Marshal(resp.Data)
	var result SearchResponse
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	return &result, nil
}

// ReadResult reports bytes evicted before this cursor consumed them.
// Position remains the offset in retained terminal history for compatibility.
type ReadResult struct {
	Output string `json:"output"`
	Position int `json:"position"`
	DroppedBytes int64 `json:"dropped_bytes,omitempty"`
}

func (c *Client) ReadChunk(name,mode,cursor string,headLines,tailLines int) (ReadResult,error) {
	resp,err:=c.send(Request{Action:"read",Name:name,Mode:mode,Cursor:cursor,HeadLines:headLines,TailLines:tailLines})
	if err!=nil { return ReadResult{},err }
	if !resp.Success { return ReadResult{},fmt.Errorf("%s",resp.Error) }
	data,err:=extractMapData(resp)
	if err!=nil { return ReadResult{},err }
	output,ok:=data["output"].(string)
	if !ok { return ReadResult{},fmt.Errorf("missing or invalid output field") }
	pos,ok:=data["position"].(float64)
	if !ok { return ReadResult{},fmt.Errorf("missing or invalid position field") }
	dropped,_:=data["dropped_bytes"].(float64)
	return ReadResult{Output:output,Position:int(pos),DroppedBytes:int64(dropped)},nil
}

func (c *Client) ReadWithCursor(name,mode,cursor string,headLines,tailLines int) (string,int,error) {
	chunk,err:=c.ReadChunk(name,mode,cursor,headLines,tailLines)
	return chunk.Output,chunk.Position,err
}

func (c *Client) Size(name string) (int, error) {
	resp, err := c.send(Request{Action: "size", Name: name})
	if err != nil {
		return 0, err
	}
	if !resp.Success {
		return 0, fmt.Errorf("%s", resp.Error)
	}
	data, err := extractMapData(resp)
	if err != nil {
		return 0, err
	}
	sizeFloat, ok := data["size"].(float64)
	if !ok {
		return 0, fmt.Errorf("missing size field")
	}
	return int(sizeFloat), nil
}

type ExecOptions struct {
	Input       string
	SettleMs    int
	WaitPattern string
	TimeoutSec  int
	SettleSet   bool
}

type ExecResult struct {
	Input    string
	Output   string
	Position int
}

func (c *Client) Exec(name string, opts ExecOptions) (*ExecResult, error) {
	initial,err:=c.ReadChunk(name,ReadModeAll,"",0,0)
	startPos:=initial.Position
	if err != nil {
		return nil, err
	}

	if err := c.Send(name, opts.Input, true); err != nil {
		return nil, err
	}

	settleMs := opts.SettleMs
	if opts.WaitPattern == "" && settleMs == 0 && !opts.SettleSet {
		settleMs = 500
	}

	timeoutSec := opts.TimeoutSec
	if timeoutSec == 0 {
		timeoutSec = 10
	}

	output, pos, err := wait.ForOutput(
		func() (string,int,error) {
			chunk,err:=c.ReadChunk(name,ReadModeAll,"",0,0)
			if err==nil && chunk.DroppedBytes!=initial.DroppedBytes { err=fmt.Errorf("history evicted during legacy execution; outcome unknown") }
			return chunk.Output,chunk.Position,err
		},
		wait.Config{
			Pattern:       opts.WaitPattern,
			SettleMs:      settleMs,
			TimeoutSec:    timeoutSec,
			StartPosition: startPos,
		},
	)

	result := &ExecResult{Input: opts.Input, Output: output, Position: pos}
	if err != nil {
		return result, err
	}

	return result, nil
}

func (c *Client) dial(deadline time.Duration) (net.Conn, *json.Decoder, *json.Encoder, error) {
	sockPath:=c.customSocketPath
	if sockPath=="" {
		var err error
		sockPath, err = SocketPath()
		if err != nil { return nil, nil, nil, err }
	}
	conn, err := DialPrivateSocket(sockPath, ClientDeadline)
	if err != nil { return nil, nil, nil, err }
	conn.SetDeadline(time.Now().Add(deadline))
	return conn, json.NewDecoder(conn), json.NewEncoder(conn), nil
}

func (c *Client) send(req Request) (*Response, error) {
	deadline := ClientDeadline
	if req.Action == "filesystem-stream-download" || req.Action == "filesystem-stream-readonly" || req.Action == "machine-stream-probe" || req.Action == "machine-raw-probe" || req.Action == "filesystem-stream-write" || req.Action == "filesystem-write" || req.Action == "machine-upload-probe" || req.Action == "filesystem-readonly" || req.Action == "machine-probe" || req.Action == "shell-exec" || req.Action == "shell-exec-guarded" || req.Action == "context-bind" || req.Action == "context-bind-instance" || req.Action == "context-enter" || req.Action == "context-leave" || req.Action == "context-recover" {
		deadline = time.Duration(req.TimeoutSec)*time.Second + ClientDeadline
	}
	if req.Action=="shell-exec-default" || req.Action=="shell-exec-guarded-default" { deadline=3600*time.Second+ClientDeadline }
	conn, dec, enc, err := c.dial(deadline)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	req.Version = ProtocolVersion
	// Lifecycle requests must also be able to reach a daemon from an older build.
	if req.Action == "daemon-status" || req.Action == "daemon-shutdown" {
		req.Version = 0
	}

	if err := enc.Encode(req); err != nil {
		return nil, err
	}

	var resp Response
	if err := dec.Decode(&resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

func extractMapData(resp *Response) (map[string]interface{}, error) {
	if resp.Data == nil {
		return nil, fmt.Errorf("response has no data")
	}
	data, ok := resp.Data.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("unexpected response format: %T", resp.Data)
	}
	return data, nil
}

func (c *Client) StopInstance(name,instance string) error {
	resp,err:=c.send(Request{Action:"stop-instance",Name:name,ExpectedInstance:instance})
	if err!=nil { return err }
	if !resp.Success { return fmt.Errorf("%s",resp.Error) }
	return nil
}

func (c *Client) KillInstance(name,instance string) error {
	resp,err:=c.send(Request{Action:"kill-instance",Name:name,ExpectedInstance:instance})
	if err!=nil { return err }
	if !resp.Success { return fmt.Errorf("%s",resp.Error) }
	return nil
}
