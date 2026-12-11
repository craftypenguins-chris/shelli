---
id: aa30da63-f962-4840-9c86-0fa940fbf644
title: "Remote files for a guarded session"
type: spec
status: done
blocked_by: []
date: 2026-12-09
labels: []
---

## What this is

An agent on one machine can read and change files on another through a guarded session it already has. The file work uses that session's execution context, including a root shell or a container after a person has approved the transition. The file size ceiling stays 1 MiB until a measurement says otherwise.

## Out of scope

A second transfer channel for gigabyte files was decided and is not built. The read-only mount and the MCP file tools were later tickets and are done.

## Comments

All seven child tickets are done. Small files stream, replace, and patch through the guarded session, with MCP tools and a read-only mount. The 1 MiB armored ceiling remains. Gigabyte transfers still need a separate bulk channel.
