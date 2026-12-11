---
id: faf476cb-a84a-4c46-bbd6-7aa8c62b8440
title: "Separate bulk channel for large files"
type: issue
status: done
blocked_by: []
parent: issues/bulk-transfer/spec.md
date: 2026-12-09
labels: []
---

## What to build

Add `shelli bulk download` and `shelli bulk upload` for files that are too large for `shelli fs`. The transfer uses the existing OpenSSH or Teleport login as the normal user, through `scp` or `tsh scp`. It does not use the guarded session's terminal, and it does not inherit a sudo shell or a container from that session.

The file streams to a temporary file and is published only after the checksum matches. A failed or cancelled transfer removes that temporary file and does not leave a partial destination. The command reports progress while it runs. There is no new maximum file size.

## Acceptance criteria

- [x] A file larger than 1 MiB downloads and uploads with a matching SHA-256, in a disposable directory
- [x] The transfer still works when a guarded session on the same host is inside sudo or a container, and the file owner is the normal login, not root and not the container
- [x] The command does not accept a context token, sudo flag, or container name
- [x] Cancelling the command leaves no published file
- [x] Progress is visible before the transfer finishes
- [x] Automated tests do not need a gigabyte fixture; a file just over 1 MiB is enough to show the armored ceiling does not apply

## Comments

Decision recorded on `issues/remote-files/issues/05-bulk-transport.md`: armored transfer stays at 1 MiB for small verified files. Gigabyte objects need this separate channel.

Implemented `shelli bulk download` and `shelli bulk upload` through scp or tsh scp as the normal login. A file just over 1 MiB round-trips when the checksum matches. Cancelling, or a checksum mismatch, publishes nothing. The command rejects `--sudo`, `--container`, and `--expect-context`. A guarded session inside a local container does not change the file owner. Full suite 17 passed, 0 failed, 192.0s (`/tmp/shelli-results-dw0wg34d`).
