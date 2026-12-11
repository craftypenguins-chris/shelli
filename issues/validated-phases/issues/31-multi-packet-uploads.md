---
id: 0ad49570-68c8-4b2e-a43a-0dff938cb451
title: "Multi-packet uploads"
type: issue
status: done
blocked_by:
  - 30-persistent-write-transactions.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

An armored write can send a file in chunks instead of one payload. The armored ceiling for this phase is 1 MiB. Inline writes stay smaller.

## Acceptance criteria

- [x] A 1 MiB armored create and replace match the source checksum

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
