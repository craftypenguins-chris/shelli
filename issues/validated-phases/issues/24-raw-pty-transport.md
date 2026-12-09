---
id: 4cf693a2-3d14-48c7-94c0-a75ca4c41970
title: "Raw PTY transport"
type: issue
status: done
blocked_by:
  - 23-staged-writes.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

A short-lived remote helper can switch the terminal to raw mode, exchange a binary packet, and restore the shell. Docker sessions reserve a detach sequence so a binary packet is not treated as a disconnect.

## Acceptance criteria

- [x] A binary packet larger than a terminal line round-trips
- [x] The shell prompt returns after the helper exits
- [x] The same packet works inside Docker

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
