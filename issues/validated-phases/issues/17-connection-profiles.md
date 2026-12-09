---
id: 866c00ce-6b96-4f41-9b55-d3b09f73730d
title: "Connection profiles"
type: issue
status: done
blocked_by:
  - 16-session-replacement.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

A private profiles.json defines local, ssh, and teleport launches. shelli create --profile uses that definition. Profiles store no passwords or keys.

## Acceptance criteria

- [x] A profile opens a guarded session
- [x] Changing the file does not change a session already created
- [x] A profile file must be owned by the user and mode 0600

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
