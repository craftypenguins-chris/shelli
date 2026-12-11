---
id: 7f9b4483-9da8-4754-a587-2e1bb04bad55
title: "Stream file transfers"
type: issue
status: done
blocked_by: []
parent: issues/remote-files/spec.md
date: 2026-12-09
labels: []
---

## What to build

Armored download and upload move the file one chunk at a time and block until a final receipt. The command does not return the whole file in one response. The 1 MiB ceiling stays. A failed transfer removes the local temporary file and does not publish a destination.

## Acceptance criteria

- [ ] A 1 MiB armored download and upload complete with the same checksum the remote file has
- [ ] No single message contains the whole file
- [ ] The sender waits for each chunk to be accepted before sending the next
- [ ] The local destination appears only after the receipt matches, and only if that path does not already exist
- [ ] A failed chunk leaves no published file
- [ ] The existing regression suite covers this on the local and remote paths already used for filesystem tests

## Comments

Armored download and upload use one chunk per socket message, and the sender waits for acknowledgement. The receipt has no file bytes. Daemon package tests passed, including the 1 MiB download and upload. The cumulative `tests/run-all.sh` suite has not been run for this change yet.
