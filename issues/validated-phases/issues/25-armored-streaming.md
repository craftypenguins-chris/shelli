---
id: 77e97225-2293-4a11-971f-e37012c12499
title: "Armored streaming transport"
type: issue
status: done
blocked_by:
  - 24-raw-pty-transport.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

The persistent helper carries packets in an ASCII encoding so terminal and Docker control sequences are not acted on. Several packets can belong to one transfer.

## Acceptance criteria

- [x] A transfer larger than one packet completes
- [x] A corrupted packet is rejected

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
