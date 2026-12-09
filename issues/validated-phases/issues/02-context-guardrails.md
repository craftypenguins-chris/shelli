---
id: a7845821-4bd8-44cc-9d81-733b4ee34ea9
title: "Explicit context guardrails"
type: issue
status: done
blocked_by:
  - 01-deterministic-execution.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli context reports the host, user, uid, shell pid, boot id, and pid and mount namespaces. exec --shell can require --expect-host, --expect-user, and --expect-context, and refuses the command when the check fails.

## Acceptance criteria

- [x] A matching context runs the command
- [x] A wrong user or stale token does not run the command
- [x] The refusal exit code is 125

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
