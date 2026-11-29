package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ShellResult distinguishes remote completion from transport failures.
type ShellResult struct {
	Output string `json:"output"`
	ExitCode int `json:"exit_code"`
	Completed bool `json:"completed"`
}

// bashQuote encodes input on a single physical terminal line.
func bashQuote(input string) string {
	var b strings.Builder
	b.WriteString("$'")
	for i := 0; i < len(input); i++ {
		c := input[i]
		if c < 32 || c >= 127 {
			fmt.Fprintf(&b, "\\%03o", c)
		} else {
			if c == '\\' || c == '\'' {
				b.WriteByte('\\')
			}
			b.WriteByte(c)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func shellFrame(id, input string) string {
	return fmt.Sprintf("builtin printf '\\036%s:B\\037'; if builtin eval %s; then builtin printf '\\036%s:E:0\\037'; else builtin printf '\\036%s:E:%%s\\037' \"$?\"; fi\n", id, bashQuote(input), id, id)
}

func parseShellFrame(raw, id string) (ShellResult, bool) {
	start := "\x1e" + id + ":B\x1f"
	i := strings.Index(raw, start)
	if i < 0 {
		return ShellResult{}, false
	}
	out := raw[i+len(start):]
	re := regexp.MustCompile("\x1e" + regexp.QuoteMeta(id) + ":E:([0-9]{1,3})\x1f")
	m := re.FindStringSubmatchIndex(out)
	if m == nil {
		return ShellResult{Output: out}, false
	}
	code, err := strconv.Atoi(out[m[2]:m[3]])
	if err != nil || code > 255 {
		return ShellResult{Output: out[:m[0]]}, false
	}
	return ShellResult{Output: out[:m[0]], ExitCode: code, Completed: true}, true
}

// handleShellExec serializes framed commands on an idle Bash PTY.
// An ambiguous failure poisons framed execution until the session is recreated.
func (s *Server) handleShellExec(req Request) Response {
	if req.TimeoutSec < 1 || req.TimeoutSec > 3600 {
		return Response{Error: "shell timeout must be between 1 and 3600 seconds"}
	}
	if strings.ContainsRune(req.Input, 0) {
		return Response{Error: "NUL is not supported in shell input"}
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return Response{Error: err.Error()}
	}
	id := hex.EncodeToString(nonce[:])
	wire := shellFrame(id, req.Input)
	if len(wire) > 3500 {
		return Response{Error: "command exceeds safe PTY line length; use a script"}
	}

	s.mu.Lock()
	h := s.handles[req.Name]
	if h == nil || h.state != StateRunning || h.pty == nil || h.screen != nil {
		s.mu.Unlock()
		return Response{Error: "shell execution requires a running non-TUI Bash session"}
	}
	if h.agentBusy || h.agentPoisoned {
		s.mu.Unlock()
		return Response{Error: "session busy or completion uncertain; recreate uncertain sessions"}
	}
	h.agentBusy = true
	p := h.pty
	s.mu.Unlock()
	completed := false
	defer func() {
		s.mu.Lock()
		h.agentBusy = false
		if !completed {
			h.agentPoisoned = true
		}
		s.mu.Unlock()
	}()

	if _, err := p.File().WriteString(wire); err != nil {
		return Response{Error: err.Error()}
	}
	deadline := time.Now().Add(time.Duration(req.TimeoutSec)*time.Second)
	var result ShellResult
	for {
		s.mu.Lock()
		same := s.handles[req.Name] == h
		running := h.state == StateRunning
		s.mu.Unlock()
		if !same {
			return Response{Error: "session replaced; remote outcome uncertain", Data: result}
		}
		raw, err := s.storage.ReadAll(req.Name)
		if err != nil {
			return Response{Error: err.Error(), Data: result}
		}
		result, completed = parseShellFrame(string(raw), id)
		if completed {
			return Response{Success: true, Data: result}
		}
		if !running || !time.Now().Before(deadline) {
			return Response{Error: "remote completion not observed; outcome uncertain; recreate session before further framed commands", Data: result}
		}
		time.Sleep(50*time.Millisecond)
	}
}

func (c *Client) ShellExec(name, input string, timeout int) (*ShellResult, error) {
	if timeout < 1 || timeout > 3600 {
		return nil, fmt.Errorf("shell timeout must be between 1 and 3600 seconds")
	}
	resp, err := c.send(Request{Action: "shell-exec", Name: name, Input: input, TimeoutSec: timeout})
	if err != nil {
		return nil, err
	}
	var result ShellResult
	if resp.Data != nil {
		if err := decodeShellResult(resp.Data, &result); err != nil {
			return nil, err
		}
	}
	if !resp.Success {
		return &result, fmt.Errorf("%s", resp.Error)
	}
	if !result.Completed {
		return &result, fmt.Errorf("missing remote completion")
	}
	return &result, nil
}

func decodeShellResult(data interface{}, result *ShellResult) error {
	b, err := json.Marshal(data)
	if err != nil { return err }
	return json.Unmarshal(b, result)
}
