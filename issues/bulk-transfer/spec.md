---
id: c45c6cb5-2417-485a-b964-68e7d14d84d0
title: "Bulk transfer for large files"
type: spec
status: done
blocked_by: []
date: 2026-12-09
labels: []
---

## What this is

Large files, such as an ISO, move on a channel that is separate from the guarded shell. The armored file commands stay the path for small verified files and keep the 1 MiB ceiling. This channel does not add a second size ceiling.

## Out of scope

The bulk channel does not enter sudo and does not enter a container. It does not change the guarded session's working directory, environment, or context stack.

## Comments

The bulk channel is `shelli bulk download` and `shelli bulk upload`. See `issues/bulk-transfer/issues/01-separate-bulk-channel.md`.
