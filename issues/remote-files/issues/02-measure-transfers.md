---
id: 085ac451-f51f-43ab-85ef-8eea5be6211d
title: "Measure file transfers"
type: issue
status: done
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

Commit 56ff59d. File was 1 MiB, SHA-256 fbbab289f7f94b25736c58be46a994c441fd02552cc6022352e3d86d2fab7c83, armored backend. Memory is peak resident set: client from `/usr/bin/time` max RSS, daemon from VmHWM.

Local host cp-odoo-staging-1.core.craftypenguins.com. Upload 2.85 s, client 11960 KB, daemon 14672 KB. Download 1.69 s, client 12412 KB, daemon 14884 KB.

Teleport host cp-craftytools-dev.core.craftypenguins.ca. Upload 2.45 s, client 11900 KB, daemon 14688 KB. Download 1.61 s, client 12540 KB, daemon 15320 KB.

Both downloads matched the source checksum. The ceiling was not raised.
