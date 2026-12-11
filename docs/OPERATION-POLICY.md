# Operation admission policy and audit (Phase 5F)

The daemon snapshots its policy from daemon.json at startup. All fields
are optional; omitted values preserve the defaults below.

```json
{
  "policy": {
    "require_guarded": false,
    "deny_sudo": false,
    "deny_docker": false,
    "deny_interactive": false,
    "max_sessions": 256,
    "max_active_operations": 64,
    "max_exec_seconds": 3600,
    "max_task_seconds": 86400,
    "max_privilege_ttl_seconds": 86400,
    "max_privilege_idle_seconds": 86400,
    "max_context_depth": 32
  },
  "audit_required": false,
  "audit_max_bytes": 16777216
}
```

Inspect the live settings with daemon status --json and compare with
daemon doctor --json. Apply deliberate configuration changes using
daemon restart --apply-config; active sessions separately require
explicit --force to disconnect.

## Admission semantics

Limits are daemon-wide, not per profile. Sessions count running records
and owned unreaped launchers. Active operations count reserved framed
executions, binds, tasks, transitions and machine operations, not legacy
raw shell commands. New work is refused rather than queued. Leave and
saved-ancestor recovery remain exempt from operation admission limits,
so cleanup can proceed at capacity. Cancellation, stop and shutdown
remain available subject to their existing ownership/lease checks.

Require guarded blocks legacy creation, raw send and unguarded framed
execution. Deny sudo/Docker restricts the corresponding explicit enter
APIs. Deny interactive restricts cooperative task creation and replies,
not cancellation. Nested depth counts children below the initial frame.
Time ceilings apply to resolved requested deadlines (including profile
defaults); values exceeding a ceiling are denied, not silently clamped.
The execution ceiling applies to synchronous framed exec, machine
operations and new context entry, not bind, leave or recovery. Task
ceiling applies to detached and cooperative tasks. Privilege ceilings
apply to resolved sudo/Docker TTL and idle duration, including profile
defaults and explicit overrides. These policies do not interrupt admitted
work, terminate remote process trees or guarantee a hard wall-clock
deadline for local transport writes or cleanup.

This is an API admission policy, **not an OS security boundary**. An
arbitrary admitted Bash command, local launcher, SSH config or process
running under the same UID can circumvent Shelli's high-level restrictions.
For actual authorization use remote accounts, sudo/PAM/Teleport policies,
OS isolation and filesystem ACLs. Do not treat deny_sudo or deny_docker
as prevention of running those binaries within arbitrary shell code.
Legacy MCP mode is not a separate policy enforcement boundary.

## Local security audit

The daemon writes metadata-only JSON lines to its private runtime:

    security-audit.jsonl
    security-audit.jsonl.1

New admission records have result "admitted"; this is evidence of local
admission, not proof that a remote command was dispatched or completed.
Policy denials have event "policy_denied" and a fixed reason code.
Existing verified exits, context transitions, task outcomes and transport
events remain. Records omit command text, tokens, task output, input
payloads and authentication material. Host, user, session, instance,
generation, depth, task identity (when already assigned), UTC time and
local UID may be present.

The per-file limit defaults to 16 MiB (4 KiB–1 GiB). Before a write would
exceed it, the current file is synced and rotated to .1, replacing the
previous generation. New writes retain at most two generations within
the configured logical size bounds; a pre-existing oversized file may
remain as the previous generation until the next rotation. Rotation is
not a complete long-term audit archive; export logs externally if needed.
The rotation counter and failure latch are per daemon process. Logs are
private but not tamper-proof against the owning UID. Abrupt failures can
leave partial records; audit files are not a distributed transaction with
the remote shell.

By default audit write failures are reported but do not block work.
With audit_required=true, session launch, framed dispatch reservation,
new context entry, private machine operations, legacy raw input and
cooperative task input require a successfully written and synced
admission record. A detected failure latches denial of further such
operations until a reviewed daemon restart. Operations admitted before
the failure are not cancelled; verified completion remains independent
of the audit result. Leave, saved-ancestor recovery, cancellation, stop
and shutdown are exempt. A strict audit failure is surfaced by daemon
status and doctor. No secrets, raw data or replay are introduced.

## Validation

Cumulative unit tests cover config bounds, capacity gates, audit
rotation, private modes, omitted sensitive fields and strict failure
latching. The existing lifecycle integration suite exercises actual
daemon admission denials, capacity reuse, context leave and configured
strict audit. Existing local/Teleport/privileged suites validate the
default policy. Full Phase 5F regression pending.

Phase 7A adds allow_filesystem_writes (default false). This permits
explicit context-pinned write grants, not actual file writes. See
[write admission](FILESYSTEM-WRITES.md) for grant expiry and limits.

Phase 7B uses the write grant for actual staged mutation. One write transaction
per daemon; no automatic retry; authorization is checked at each dispatch and
commit admission is audited separately. See [Filesystem writes](FILESYSTEM-WRITES.md).
