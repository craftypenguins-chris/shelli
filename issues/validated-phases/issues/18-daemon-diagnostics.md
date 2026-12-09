---
id: eedc202a-2f31-4aaa-a517-9c457bb4b02e
title: "Daemon configuration and diagnostics"
type: issue
status: done
blocked_by:
  - 17-connection-profiles.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli version, daemon status, daemon config, and daemon doctor report the running binary and the configured limits. Restart applies a config change only with --apply-config.

## Acceptance criteria

- [x] doctor reports a running daemon whose binary does not match the command
- [x] An invalid config refuses restart before the old daemon is stopped

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
