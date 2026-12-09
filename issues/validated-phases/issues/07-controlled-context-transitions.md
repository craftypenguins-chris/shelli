---
id: 8e81856a-1775-4c71-8164-7e820715cfee
title: "Controlled context transitions"
type: issue
status: done
blocked_by:
  - 06-private-daemon-access.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli enter --sudo, enter --docker, and enter --shell move into a new Bash and verify the destination. shelli leave returns to the recorded parent. An unexpected child exit quarantines the session instead of running the next command in the parent.

## Acceptance criteria

- [x] sudo with a fresh Duo approval reaches uid 0
- [x] A Docker container gets its own context
- [x] leave restores the exact parent
- [x] A child that exits on its own does not fall through

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
