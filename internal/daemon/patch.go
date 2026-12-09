package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// ApplyUnifiedDiff applies a unified diff to src. Context and removed
// lines must match src. A mismatch returns an error and no bytes.
func ApplyUnifiedDiff(src, diff []byte) ([]byte, error) {
	lines, trailingNL := splitDiffLines(src)
	hunks, err := parseUnifiedHunks(string(diff))
	if err != nil { return nil, err }
	if len(hunks) == 0 { return nil, fmt.Errorf("PATCH_REJECTED: diff has no hunks") }
	cursor := 0
	var out []string
	for _, h := range hunks {
		start := h.oldStart
		if start == 0 { start = 1 }
		start--
		if start < cursor || start > len(lines) { return nil, fmt.Errorf("PATCH_REJECTED: hunk is out of order") }
		out = append(out, lines[cursor:start]...)
		cursor = start
		oldSeen, newSeen := 0, 0
		for oldSeen < h.oldCount || newSeen < h.newCount {
			if len(h.body) == 0 { return nil, fmt.Errorf("PATCH_REJECTED: hunk ended early") }
			line := h.body[0]
			h.body = h.body[1:]
			if len(line) == 0 { return nil, fmt.Errorf("PATCH_REJECTED: empty hunk line") }
			text := line[1:]
			switch line[0] {
			case ' ':
				if cursor >= len(lines) || lines[cursor] != text { return nil, fmt.Errorf("PATCH_REJECTED: context does not match") }
				out = append(out, text)
				cursor++
				oldSeen++
				newSeen++
			case '-':
				if cursor >= len(lines) || lines[cursor] != text { return nil, fmt.Errorf("PATCH_REJECTED: removed line does not match") }
				cursor++
				oldSeen++
			case '+':
				out = append(out, text)
				newSeen++
			case '\\':
				return nil, fmt.Errorf("PATCH_REJECTED: newline marker is not supported")
			default:
				return nil, fmt.Errorf("PATCH_REJECTED: invalid hunk line")
			}
		}
		if len(h.body) != 0 { return nil, fmt.Errorf("PATCH_REJECTED: extra hunk lines") }
	}
	out = append(out, lines[cursor:]...)
	joined := strings.Join(out, "\n")
	if trailingNL || (len(src) == 0 && len(out) > 0) {
		if len(out) > 0 { joined += "\n" }
	}
	return []byte(joined), nil
}

type unifiedHunk struct {
	oldStart, oldCount, newCount int
	body []string
}

func parseUnifiedHunks(diff string) ([]unifiedHunk, error) {
	raw := strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n")
	var hunks []unifiedHunk
	var cur *unifiedHunk
	for _, line := range raw {
		if strings.HasPrefix(line, "@@") {
			if cur != nil { hunks = append(hunks, *cur) }
			h, err := parseHunkHeader(line)
			if err != nil { return nil, err }
			cur = &h
			continue
		}
		if cur == nil || line == "" || strings.HasPrefix(line, "diff ") || strings.HasPrefix(line, "index ") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "+++") {
			continue
		}
		cur.body = append(cur.body, line)
	}
	if cur != nil { hunks = append(hunks, *cur) }
	return hunks, nil
}

func parseHunkHeader(line string) (unifiedHunk, error) {
	var h unifiedHunk
	rest, ok := strings.CutPrefix(line, "@@ ")
	if !ok { return h, fmt.Errorf("PATCH_REJECTED: invalid hunk header") }
	end := strings.Index(rest, " @@")
	if end < 0 { return h, fmt.Errorf("PATCH_REJECTED: invalid hunk header") }
	parts := strings.Split(rest[:end], " ")
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "-") || !strings.HasPrefix(parts[1], "+") {
		return h, fmt.Errorf("PATCH_REJECTED: invalid hunk header")
	}
	oldStart, oldCount, err := parseHunkRange(parts[0][1:])
	if err != nil { return h, err }
	_, newCount, err := parseHunkRange(parts[1][1:])
	if err != nil { return h, err }
	h.oldStart, h.oldCount, h.newCount = oldStart, oldCount, newCount
	return h, nil
}

func parseHunkRange(s string) (int, int, error) {
	startText, countText, found := strings.Cut(s, ",")
	start, err := strconv.Atoi(startText)
	if err != nil || start < 0 { return 0, 0, fmt.Errorf("PATCH_REJECTED: invalid hunk header") }
	count := 1
	if found {
		count, err = strconv.Atoi(countText)
		if err != nil || count < 0 { return 0, 0, fmt.Errorf("PATCH_REJECTED: invalid hunk header") }
	}
	return start, count, nil
}

func splitDiffLines(src []byte) ([]string, bool) {
	if len(src) == 0 { return nil, false }
	trailing := src[len(src)-1] == '\n'
	text := strings.TrimSuffix(string(src), "\n")
	return strings.Split(text, "\n"), trailing
}

// FilesystemPatch reads the remote file, checks it is still expectVersion,
// applies diff, and publishes through the existing replacement write.
func (c *Client) FilesystemPatch(name string, path []byte, diff []byte, backend string, timeout int, guard ShellGuard, instance string, generation int, expectVersion string) (FSMetadata, error) {
	if expectVersion == "" || !validFSDigest(expectVersion) { return FSMetadata{}, fmt.Errorf("PATCH_REJECTED: expected version required") }
	if timeout < 1 || timeout > 30 { return FSMetadata{}, fmt.Errorf("INVALID_REQUEST: timeout 1–30 seconds required") }
	statReq := FSRequest{Backend: backend, Operation: "stat", Path: path, ExpectedInstance: instance, ExpectedGeneration: generation}
	meta, err := c.Filesystem(name, statReq, timeout, guard)
	if err != nil { return FSMetadata{}, err }
	if meta.Metadata == nil || meta.Metadata.Type != "file" { return FSMetadata{}, fmt.Errorf("PATCH_REJECTED: remote path is not a regular file") }
	if meta.Metadata.Version != expectVersion { return FSMetadata{}, fmt.Errorf("CONFLICT: file version changed") }
	limit := FSWriteLimit(backend)
	if meta.Metadata.Size > int64(limit) { return FSMetadata{}, fmt.Errorf("PATCH_REJECTED: file exceeds %d bytes", limit) }
	statReq.ExpectedVersion = meta.Metadata.Version
	original, err := c.readRemoteFile(name, statReq, int(meta.Metadata.Size), timeout, guard)
	if err != nil { return FSMetadata{}, err }
	updated, err := ApplyUnifiedDiff(original, diff)
	if err != nil { return FSMetadata{}, err }
	if len(updated) > limit { return FSMetadata{}, fmt.Errorf("PATCH_REJECTED: patched file exceeds %d bytes", limit) }
	writeTimeout := timeout
	if backend == FSBackendArmored && len(updated) > MaxFSWriteBytes { writeTimeout = 120 }
	sum := sha256.Sum256(original)
	wrote, err := c.FilesystemWrite(name, FSWriteRequest{
		Backend: backend, Path: path, Data: updated,
		ExpectedVersion: expectVersion, ExpectedSHA256: hex.EncodeToString(sum[:]),
	}, writeTimeout, guard, instance, generation)
	if err != nil { return FSMetadata{}, err }
	statReq.ExpectedVersion = ""
	after, err := c.Filesystem(name, statReq, timeout, guard)
	if err != nil { return FSMetadata{}, err }
	if after.Metadata == nil || after.Metadata.Version == expectVersion || after.Metadata.Size != int64(wrote.Size) {
		return FSMetadata{}, fmt.Errorf("INTEGRITY: patched version was not published")
	}
	return *after.Metadata, nil
}

func (c *Client) readRemoteFile(name string, req FSRequest, size, timeout int, guard ShellGuard) ([]byte, error) {
	if size == 0 { return []byte{}, nil }
	if req.Backend == FSBackendArmored {
		var buf bytes.Buffer
		_, err := c.FilesystemDownload(name, req, size, timeout, guard, &buf)
		if err != nil { return nil, err }
		return buf.Bytes(), nil
	}
	var out bytes.Buffer
	for offset := 0; offset < size; {
		req.Operation = "read"
		req.Offset = int64(offset)
		req.Length = min(MaxFSRead, size-offset)
		part, err := c.Filesystem(name, req, timeout, guard)
		if err != nil { return nil, err }
		if len(part.Data) != req.Length { return nil, fmt.Errorf("INTEGRITY: short read") }
		out.Write(part.Data)
		offset += len(part.Data)
	}
	return out.Bytes(), nil
}
