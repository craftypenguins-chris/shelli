---
id: d66f9b41-dff1-4da6-bbed-8a576ffbe0b6
title: "Decide on a bulk transport"
type: issue
status: done
blocked_by:
  - 02-measure-transfers.md
parent: issues/remote-files/spec.md
date: 2026-12-09
labels: []
---

## What to build

Look at the measurement and decide whether the armored session transfer is enough, or whether a separate bulk channel is worth building. A separate channel does not inherit a sudo or container context unless that is proved. Do not start that channel in this ticket.

## Acceptance criteria

- [ ] The decision is written on this ticket and names the measurement it used
- [ ] No second transport is implemented here

## Comments

Decision, using the measurement on `02-measure-transfers.md` (commit 56ff59d, 1 MiB, about 1.6 to 2.9 seconds, daemon peak near 15 MB): the armored session transfer stays the path for small verified files. It is not the path for gigabyte objects such as an ISO.

Nothing else transfers those files today. A separate bulk channel is required and is not built. That channel does not inherit a sudo or container context unless that is proved later. No second transport was implemented in this ticket.
