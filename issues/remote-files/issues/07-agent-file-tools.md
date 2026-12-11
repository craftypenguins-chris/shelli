---
id: 93107217-7c90-4ed2-943c-e8485b327727
title: "Agent tools for remote files"
type: issue
status: done
blocked_by:
  - 04-patch-files.md
parent: issues/remote-files/spec.md
date: 2026-12-09
labels: []
---

## What to build

MCP tools expose the file commands that already exist, and they go through the guarded session. They do not open a second connection or skip the context check.

## Acceptance criteria

- [ ] An MCP client can stat, read, and download through a guarded session
- [ ] A write tool is available only where the command-line write is available
- [ ] A context mismatch is refused the same way as on the command line

## Comments

MCP tools `fs_stat`, `fs_read`, `fs_download` and `fs_write` use the existing guarded-session filesystem client. A write without a grant is refused with the same policy error as the command line. A wrong context token is refused with `machine context expectation mismatch`, which is the same refusal `shelli fs stat` returns. The test uses a disposable directory. `go test ./internal/mcp` passed.
