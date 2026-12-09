package mcp

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/schovi/shelli/internal/daemon"
)

type fsPinArgs struct {
	Name             string `json:"name"`
	Path             string `json:"path"`
	ExpectInstance   string `json:"expect_instance"`
	ExpectGeneration int    `json:"expect_generation"`
	ExpectContext    string `json:"expect_context"`
	Backend          string `json:"backend"`
	TimeoutSec       int    `json:"timeout_sec"`
	Offset           int64  `json:"offset"`
	Length           int    `json:"length"`
	LocalPath        string `json:"local_path"`
	ContentBase64    string `json:"content_base64"`
	Create           bool   `json:"create"`
	ExpectVersion    string `json:"expect_version"`
	ExpectSHA256     string `json:"expect_sha256"`
}

func (a fsPinArgs) pins() (daemon.ShellGuard, error) {
	if a.Name == "" || a.Path == "" || a.ExpectInstance == "" || a.ExpectGeneration < 1 || a.ExpectContext == "" {
		return daemon.ShellGuard{}, fmt.Errorf("name, path, expect_instance, expect_generation and expect_context are required")
	}
	if a.TimeoutSec == 0 {
		a.TimeoutSec = 10
	}
	return daemon.ShellGuard{Context: a.ExpectContext}, nil
}

func (a fsPinArgs) request(op string) daemon.FSRequest {
	return daemon.FSRequest{
		Backend: a.Backend, Operation: op, Path: []byte(a.Path),
		ExpectedInstance: a.ExpectInstance, ExpectedGeneration: a.ExpectGeneration,
	}
}

func (r *ToolRegistry) registerFSTools() {
	pins := map[string]interface{}{
		"name":              map[string]interface{}{"type": "string"},
		"path":              map[string]interface{}{"type": "string"},
		"expect_instance":   map[string]interface{}{"type": "string"},
		"expect_generation": map[string]interface{}{"type": "integer"},
		"expect_context":    map[string]interface{}{"type": "string"},
		"backend":           map[string]interface{}{"type": "string"},
		"timeout_sec":       map[string]interface{}{"type": "integer"},
	}
	required := []string{"name", "path", "expect_instance", "expect_generation", "expect_context"}
	statSchema := map[string]interface{}{"type": "object", "properties": pins, "required": required}
	readProps := copyMap(pins)
	readProps["offset"] = map[string]interface{}{"type": "integer"}
	readProps["length"] = map[string]interface{}{"type": "integer"}
	readSchema := map[string]interface{}{"type": "object", "properties": readProps, "required": required}
	downloadProps := copyMap(pins)
	downloadProps["local_path"] = map[string]interface{}{"type": "string"}
	downloadSchema := map[string]interface{}{"type": "object", "properties": downloadProps, "required": append(append([]string{}, required...), "local_path")}
	writeProps := copyMap(pins)
	writeProps["content_base64"] = map[string]interface{}{"type": "string"}
	writeProps["create"] = map[string]interface{}{"type": "boolean"}
	writeProps["expect_version"] = map[string]interface{}{"type": "string"}
	writeProps["expect_sha256"] = map[string]interface{}{"type": "string"}
	writeSchema := map[string]interface{}{"type": "object", "properties": writeProps, "required": append(append([]string{}, required...), "content_base64")}
	r.register("fs_stat", "Stat a remote file through a guarded session. Requires the same context pins as the command line.", statSchema, r.callFSStat)
	r.register("fs_read", "Read a byte range from a remote file through a guarded session.", readSchema, r.callFSRead)
	r.register("fs_download", "Download a remote file to a local path through a guarded session. Refuses to overwrite.", downloadSchema, r.callFSDownload)
	r.register("fs_write", "Write a remote file through a guarded session. Uses the same grant, pins and create-or-replace rules as shelli fs write.", writeSchema, r.callFSWrite)
}

func copyMap(in map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func toolJSON(v any) (*CallToolResult, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return &CallToolResult{Content: []ContentBlock{{Type: "text", Text: string(data)}}}, nil
}

func (r *ToolRegistry) callFSStat(raw json.RawMessage) (*CallToolResult, error) {
	var a fsPinArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, err
	}
	guard, err := a.pins()
	if err != nil {
		return nil, err
	}
	res, err := r.client.Filesystem(a.Name, a.request("stat"), timeoutOr(a.TimeoutSec), guard)
	if err != nil {
		return nil, err
	}
	return toolJSON(res.Metadata)
}

func (r *ToolRegistry) callFSRead(raw json.RawMessage) (*CallToolResult, error) {
	var a fsPinArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, err
	}
	guard, err := a.pins()
	if err != nil {
		return nil, err
	}
	if a.Length == 0 {
		a.Length = daemon.MaxFSRead
	}
	req := a.request("read")
	req.Offset, req.Length = a.Offset, a.Length
	res, err := r.client.Filesystem(a.Name, req, timeoutOr(a.TimeoutSec), guard)
	if err != nil {
		return nil, err
	}
	return toolJSON(map[string]any{"content_base64": base64.StdEncoding.EncodeToString(res.Data), "size": len(res.Data), "sha256": res.SHA256, "eof": res.EOF})
}

func (r *ToolRegistry) callFSDownload(raw json.RawMessage) (*CallToolResult, error) {
	var a fsPinArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, err
	}
	guard, err := a.pins()
	if err != nil {
		return nil, err
	}
	if a.LocalPath == "" {
		return nil, fmt.Errorf("local_path is required")
	}
	timeout := timeoutOr(a.TimeoutSec)
	meta, err := r.client.Filesystem(a.Name, a.request("stat"), timeout, guard)
	if err != nil {
		return nil, err
	}
	if meta.Metadata == nil || meta.Metadata.Type != "file" || meta.Metadata.Size > daemon.MaxFSInlineFile {
		return nil, fmt.Errorf("download requires a regular file of at most 1 MiB")
	}
	var body []byte
	if a.Backend == daemon.FSBackendArmored {
		req := a.request("stat")
		req.ExpectedVersion = meta.Metadata.Version
		var buf bytes.Buffer
		got, err := r.client.FilesystemDownload(a.Name, req, int(meta.Metadata.Size), timeout, guard, &buf)
		if err != nil {
			return nil, err
		}
		body = buf.Bytes()
		if got.SHA256 == "" {
			return nil, fmt.Errorf("INTEGRITY: download checksum missing")
		}
	} else {
		body, err = readInline(r.client, a, int(meta.Metadata.Size), timeout, guard)
		if err != nil {
			return nil, err
		}
	}
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	if int64(len(body)) != meta.Metadata.Size {
		return nil, fmt.Errorf("INTEGRITY: short download")
	}
	dest, err := filepath.Abs(a.LocalPath)
	if err != nil {
		return nil, err
	}
	if _, err = os.Lstat(dest); err == nil {
		return nil, fmt.Errorf("destination exists; refusing overwrite")
	}
	f, err := os.CreateTemp(filepath.Dir(dest), ".shelli-download-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(body); err != nil {
		f.Close()
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	if err = os.Link(f.Name(), dest); err != nil {
		return nil, fmt.Errorf("publish download (no overwrite): %w", err)
	}
	return toolJSON(map[string]any{"destination": dest, "size": len(body), "sha256": digest, "version": meta.Metadata.Version})
}

func readInline(c *daemon.Client, a fsPinArgs, size, timeout int, guard daemon.ShellGuard) ([]byte, error) {
	var out bytes.Buffer
	for offset := 0; offset < size; {
		req := a.request("read")
		req.Offset = int64(offset)
		req.Length = min(daemon.MaxFSRead, size-offset)
		part, err := c.Filesystem(a.Name, req, timeout, guard)
		if err != nil {
			return nil, err
		}
		if len(part.Data) != req.Length {
			return nil, fmt.Errorf("INTEGRITY: short read")
		}
		out.Write(part.Data)
		offset += len(part.Data)
	}
	return out.Bytes(), nil
}

func (r *ToolRegistry) callFSWrite(raw json.RawMessage) (*CallToolResult, error) {
	var a fsPinArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, err
	}
	guard, err := a.pins()
	if err != nil {
		return nil, err
	}
	if a.Create && (a.ExpectVersion != "" || a.ExpectSHA256 != "") || !a.Create && (a.ExpectVersion == "" || a.ExpectSHA256 == "") {
		return nil, fmt.Errorf("choose create or both expect_version and expect_sha256")
	}
	data, err := base64.StdEncoding.DecodeString(a.ContentBase64)
	if err != nil {
		return nil, fmt.Errorf("content_base64: %w", err)
	}
	if len(data) > daemon.FSWriteLimit(a.Backend) {
		return nil, fmt.Errorf("content exceeds %d bytes", daemon.FSWriteLimit(a.Backend))
	}
	timeout := timeoutOr(a.TimeoutSec)
	if a.Backend == daemon.FSBackendArmored && len(data) > daemon.MaxFSWriteBytes {
		timeout = 120
	}
	wrote, err := r.client.FilesystemWrite(a.Name, daemon.FSWriteRequest{
		Backend: a.Backend, Path: []byte(a.Path), Data: data, Create: a.Create,
		ExpectedVersion: a.ExpectVersion, ExpectedSHA256: a.ExpectSHA256,
	}, timeout, guard, a.ExpectInstance, a.ExpectGeneration)
	if err != nil {
		return nil, err
	}
	return toolJSON(wrote)
}

func timeoutOr(v int) int {
	if v == 0 {
		return 10
	}
	return v
}
