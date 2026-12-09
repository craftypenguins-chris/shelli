---
id: d66f9b41-dff1-4da6-bbed-8a576ffbe0b6
title: "Decide on a bulk transport"
type: issue
status: ready-for-human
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

Measurement is on `02-measure-transfers.md`. A 1 MiB armored transfer took about 1.6 to 2.9 seconds, and the daemon peaked near 15 MB. This ticket still needs a person to decide whether that is enough. No second transport was started.
