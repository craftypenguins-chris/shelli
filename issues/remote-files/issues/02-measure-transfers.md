---
id: 085ac451-f51f-43ab-85ef-8eea5be6211d
title: "Measure file transfers"
type: issue
status: ready-for-agent
blocked_by:
  - 01-stream-file-transfers.md
parent: issues/remote-files/spec.md
date: 2026-12-09
labels: []
---

## What to build

Record wall time and peak memory for a 1 MiB armored download and upload, on the local machine and once over Teleport. This is evidence. It does not raise the file-size ceiling and it does not choose a second transport.

## Acceptance criteria

- [ ] Results name the commit, the host, the wall time, and the peak memory of the client and the daemon
- [ ] The file transferred is 1 MiB and uses the streamed armored path
- [ ] The ticket records the numbers and stops

## Comments
