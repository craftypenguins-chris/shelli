# Shelli — master development roadmap

Status: living project plan for feature/agent-execution (draft PR #1).
Last consolidated: 2026-11-29. This is the project-wide source of truth for
sequencing and acceptance gates. Proposed command syntax is not a shipped API.

## 1. Vision and scope

Enable Cursor and other agents running on a primary remote workspace host to
operate secondary remote systems as reliably as a local terminal and, eventually,
a local filesystem. Keep the upstream Shelli model: one local daemon per user
and runtime directory, independent named persistent PTYs, no mandatory remote
agent or new inbound service. Support standard OpenSSH, Teleport SSH, human
Duo approval, nested sudo, Docker and eventually other shell transports.
Do not make SSH, Teleport, Docker or FUSE mandatory for core operation.

Preserve backward compatibility for unmanaged terminal sessions (including
REPLs and TUIs). Managed Linux/Bash sessions are opt-in and fail closed when
identity or command outcome is uncertain. Context guardrails protect against
accidental wrong-context operations, not malicious agents, arbitrary shell code,
or compromised hosts. OS permissions, Teleport policy, audit recording and
human authorization remain authoritative.

## 2. Baseline — implemented and validated to date

| Capability | Status |
|---|---|
| Upstream persistent PTYs, named sessions, output history and read cursors | Existing |
| Raw asynchronous send, read --follow, raw Ctrl+C | Existing (unmanaged) |
| Legacy settle/pattern exec and MCP tools | Existing |
| Framed exec --shell, remote status, JSON, persistent cwd/env/functions | Local and Teleport integration passed |
| Explicit host/user/context checks, guard rejection 125 | Local and Teleport integration passed |
| Manual sudo/Duo and Docker entry/exit with context verification | Teleport integration passed |
| Timeout quarantine | Local integration passed |
| Daemon status/start/stop/restart; active-session force protection | CLI integration passed |
| Legacy daemon restart on Linux via socket peer and pidfd | Validated on development workspace |
| Independent simultaneous guarded sessions on same host | Architecture supports named sessions; dedicated concurrency tests pending |
| Managed context stack, controlled transitions, tracked tasks, filesystem API | Planned |
| Native Cursor filesystem, new MCP parity, production CI | Planned |

Evidence: user-provided successful runs on 2026-11-29 of
tests/daemon-lifecycle.sh, tests/agent-execution.sh (local), and
tests/agent-execution.sh --teleport ... --sudo --container ... .
The remote test verified ordinary user -> root -> Docker -> root -> original
user, rejecting stale tokens in child contexts. This is not a claim of
production readiness or comprehensive race/CI/platform coverage.
Current user guide: [AGENT-EXECUTION.md](AGENT-EXECUTION.md).
Detailed filesystem design: [REMOTE-FILESYSTEM-PLAN.md](REMOTE-FILESYSTEM-PLAN.md).

Known limitations: framed output buffered, stdout/stderr merged, 3500-byte
encoded PTY line limit, 1–3600 second framed timeout, whole-history scanning,
Bash eval conditional changes errexit semantics, no managed cancellation,
raw input blocked while framed command active, timeout does not prove remote
cancellation, named cursor size/read race, terminal OSC response leakage
observed, no automatic readiness detection or reconnect, daemon restart
disconnects sessions and uses default startup settings. File-backed history
survives restart, memory history does not. MCP still uses legacy exec.

## 3. Architecture and invariants

CLI / MCP / future editor or mount -> local daemon -> session registry ->
per-session context manager + operation lease -> execution/task engine or
remote filesystem service -> PTY or explicitly verified optional bulk channel.

Every managed session owns unique instance ID, expected initial identity,
observed context stack, generation/epoch, readiness state, command/task lease,
history and cursors. Session names are labels, not durable identities. Multiple
sessions to one server may run independently (ordinary user, administrator,
container, logs, build); one PTY may have only one active writer/operation.
No global lock held while waiting for network, MFA or command completion.
Session separation is not filesystem or OS isolation.

Context token initially binds hostname, effective username/UID, shell PID,
boot ID, PID and mount namespaces. Verify in the same framed operation, not
with a separate unguarded preflight. Explicit expectations may narrow stored
identity, never override it. No silent repinning or retry after mismatch.
A session/context generation change invalidates any task input handles,
filesystem handles and mounts that depend on it. No automatic fall-through
from a terminated container to root host. A managed session can be inspected
while quarantined but cannot issue arbitrary further input until verified
recovery or recreation. Structured errors distinguish rejected/not executed
from completed nonzero and unknown outcome.

## 4. Ordered implementation milestones

P0/P1/P2 in earlier discussions indicated relative priority, not completion.
This sequence prioritizes shared safety foundations before writes and native
mounts; independent test/CI work may be done alongside any milestone.

### Phase 1 — deterministic execution (completed baseline)

Maintain framed Bash execution, exact completion/exit codes, JSON results,
shell state and compatibility. Preserve existing local/remote tests.
Address identified Bash/PTY limitations in Phase 4 rather than claiming
full POSIX shell semantics now.

### Phase 2 — explicit guards and daemon lifecycle (completed baseline)

Maintain host, user and context checks and fail-closed timeout behavior.
Maintain native daemon status/start/stop/restart (force only for active
sessions or legacy upgrade), socket-based shutdown, startup locking and
persistent stopped records. Legacy upgrade is Linux/pidfd dependent.
Regression suites already passed on approved development system.
Future lifecycle enhancements in Phase 5.

### Phase 3 — daemon-managed contexts (IN PROGRESS, P0)

3A/3B local and two-session Teleport integration passed on 2026-11-29.
Guarded custom launchers use @SHELLI_BASH@ for the nonce prompt and explicit
context --bind. See AGENT-EXECUTION.md and tests/managed-context.sh.
3C local unit, CLI lifecycle/access and managed local/Teleport regressions
passed on 2026-11-29; distinct-UID test still pending. See ACCESS-CONTROL.md.
3D local and Teleport sudo/Docker/nested Bash transitions passed on 2026-11-29;
user confirmed observed Duo approval with --fresh-auth. 3E/3F reporting, idle detection, inherited privilege limits, explicit recovery
and structured audit passed local and Teleport integration on 2026-11-29.
Real Duo denial/timeout and distinct-UID verification are outstanding.

Proposed CLI:
    shelli create dev-user --guarded --expect-host HOST --expect-user USER --cmd '...'
    shelli context dev-user --json
    shelli context dev-user --tree
    shelli exec dev-user --shell 'whoami'
    shelli enter dev-admin --sudo
    shelli enter dev-admin --docker cp-tools
    shelli enter dev-admin --cmd 'bash --noprofile --norc -i'
    shelli leave dev-admin

Implementation slices:
3A. Add managed state and explicit bind/readiness. Initial host and user
expectations mandatory for guarded creation; wait for verified Bash readiness
without feeding commands into login/MFA prompts. If readiness not established,
stay unbound. Expose pending auth and bounded diagnostics, not secret input.
3B. Pin context token in daemon. Auto-apply it to framed exec; reject legacy
exec/raw send/clear or other conflicting operations for managed sessions.
Allow observation through read/info, controlled transition and input APIs.
Audit existing CLI and MCP bypass paths; shell commands themselves are not
a privilege sandbox. Guard rejection must be machine readable.
3C. Private daemon access hardening (implemented, validation pending):
validate runtime/data/lock/history/log ownership and modes, reject unsafe
symlinks/hard links, enforce socket mode 0600 and Linux bidirectional kernel
peer UID verification. Preserve existing runtime location until explicit XDG
migration design. No same-UID isolation claim. Tests and security docs required.
3D. Implement exclusive transition lease for enter/leave. Check parent before
sending transition, require explicit destination expectations and verify new
identity (including independently determined Docker identity where feasible).
Verify root UID and unchanged expected host/namespace for sudo; do not infer
success from prompt alone. Generic --cmd must be explicit and require reviewed
destination identity; no arbitrary auto-trust. Keep MFA human-operated, allow
only scoped interaction needed for authentication; never collect OTPs.
Leave only after exact parent verification; do not pop stack prematurely.
3E. Enhance list/info/context output: current/expected host/user, depth, status
(unbound, authenticating, ready, executing, transitioning, uncertain, stopped),
generation and task ID when available. Expose structured JSON.
3F. Privilege authorization expiry and explicit recovery: deny new privileged
operations after expiry, require explicit verified leave or session closure.
Do not silently switch execution context on expiry. No automatic renewal.
 inspect known identity without running arbitrary
commands; verify idle shell and expected saved context, require user-approved
rebind when identity changes, otherwise recreate. Never automatically refresh
the token after error. Keep a separate session for tasks/logs when desired.

Acceptance: local + approved Teleport/Duo/Docker tests, unexpected child exit,
stale context on same host, wrong host/user, concurrent attempts within one
session rejected, two or more named sessions to same host with independent
cwd/env/user/stack and concurrent commands; timeout one session does not
quarantine the other. No automated MFA responses. Existing tests pass.

### Phase 4 — managed tasks, streaming and shared protocol hardening (P0)

Preserve existing send/read --follow and cursors for unmanaged sessions.
Do not rebuild terminal capture; extend framed execution with daemon-owned
task records, bounded incremental routing and precise lifecycle.

Proposed CLI:
    shelli exec dev-build --shell --detach 'make build'
    shelli exec dev-build --shell --follow --timeout 7200 'make build'
    shelli task list [--session SESSION]
    shelli task status TASK_ID --json
    shelli task output TASK_ID --follow
    shelli task wait TASK_ID
    shelli task cancel TASK_ID
    shelli task input TASK_ID ...

4A. Initial slice validated locally and via Teleport/sudo/Docker on 2026-11-29: incremental command/transition
frame capture before history, bounded output, prompt suffix observation, atomic
terminal cursor reads, eviction accounting and named follow readers. Full safe
OSC/DCS filtering and private machine payload routing remain outstanding.
Target: incremental frame parser and machine-data routing before history; bounded
memory and explicit truncation, unique task/frame ID, no repeated whole-history
scans. Preserve visible terminal behavior. Atomic read+cursor advancement,
including same-cursor concurrency, truncation and memory backend. Filter or
escape OSC/DCS/control responses safely, test split sequences, distinguish
raw vs safe output. Do not imply true separate stdout/stderr from a PTY.
4B. Initial implementation validated locally and via Teleport on 2026-11-29: guarded-only detached
execution, durable acceptance/terminal metadata, bounded volatile task output,
status/list/output/wait, nonzero exit propagation and unknown recovery. Task
output snapshots use independent byte offsets and conservative terminal-safe
ASCII display. Streaming/follow added in 4C; cancellation remains 4D.
Task records with session instance, context generation, start/end,
state, result, output offsets and completion certainty. States queued only if
explicitly supported; otherwise starting/running/completed/failed/cancelled/
unknown. A remote nonzero exit is a completed task, not transport failure.
Detach returns ID immediately after task accepted; wait/follow client exit
does not terminate task. Retain result until documented TTL or cleanup.
Task history may persist but live tasks do not survive daemon restart;
recover interrupted records as outcome unknown, not automatically replayed.
4C. Validated locally and over Teleport: per-task follow and
combined exec --follow, independent absolute offsets, bounded 8 MiB rolling
capture with explicit observer loss, printable UTF-8/control escaping, and
detached deadlines up to 24h. Polling observers never pin output or block PTY
capture. Persistent task output and full terminal-history sanitization remain
outstanding. No unlimited execution deadline yet.
Target: live per-task output, independent readers, backpressure, bounded output,
configurable deadlines beyond one hour, explicit no-deadline option with
policy limits if appropriate. Keep command completion/status independent of
reader connection; support long-lived journalctl -f/tail -f in dedicated
sessions. Ctrl+C while following only detaches observer by default.
4D. Validated by full 17-suite regression on 2026-11-29 (90.0s; 211 Go pass events plus one optional skip in each normal/race run). Controlled input and cancel scoped to active task/generation; signal via
PTY only if target still owns lease. Ctrl+C is a request, not proof of remote
termination (command can trap/ignore it). Verify completion frame and same
idle context before reuse; if timeout, disconnect or ambiguous cancellation,
quarantine. Do not blindly send to parent shell after a nested context exits.
Explicit interactive mode for approved prompts; no sensitive logging or
automatic MFA. Do not add unsupervised stdin to ordinary framed mode.
4E. Initial receive-only implementation validated by 17-suite full regression on 2026-11-29 (131.5s): synthetic
machine probe, bounded private routing with strict length/digest validation,
verified lease and quarantine on uncertain framing. Shared protocol for filesystem payloads: bounded ASCII/base64 framing,
no echoed transfer payload or file contents in normal history, strict parsing,
context checks per operation and lease across multi-step requests. External
Teleport session recording remains in force. See filesystem M0.

Acceptance: simultaneous tasks on separate sessions, single-session collision,
quiet task, streaming before completion, detach/wait/status/exit code,
long task, cancel/ignore SIGINT/disconnect, safe interactive input, terminal
mode recovery, two readers, split frames, cursor race and bounded-memory tests.
Filesystem M1 waits for required Phase 3/4 foundation; full task feature set
need not block read-only work once that dependency gate passes.

### Phase 5 — reliability, lifecycle and profiles (P1, cross-cutting)

- Fix atomic cursor reads and terminal escape handling as early Phase 4 slices.
- Session readiness/auth timeout and connection loss detection; no automatic
  replay/reconnect with unverified identity. Explicit recovery of safe idle
  shell where possible; otherwise recreate, preserve history.
- create --replace-stopped; never overwrite a running session. Unique instance
  IDs protect stale requests. Optional archival/TTL, bounded disk retention.
- Profiles (proposed YAML or other documented config): command, guarded mode,
  expected host/user, timeouts and optional filesystem policy. No passwords,
  tokens or OTPs in config. Profile selection does not imply approval/elevation.
  Multiple named sessions may use same profile; no cross-session context sharing.
- Daemon status exposes version/protocol/uptime, active tasks and session
  counts; clear errors without unnecessary usage dumps; stop/restart check
  tasks/mounts and coordinate cleanup; preserve supported custom config on
  restart (current restart uses defaults). No silent auto-start from passive
  status/stop or task queries where inappropriate.
- Robust PTY lifecycle, wait ownership, startup race, runtime permissions,
  socket protocol capability negotiation, explicit older-daemon errors.
- Separate machine payloads, human output and task metadata; secure local
  history, audit events without secrets, limits and cleanup.
- Restricted session/profile capabilities and daemon-enforced policy across
  CLI/MCP; distinguish operational guardrails from true OS isolation.
  See ACCESS-CONTROL.md.
- GitHub Actions: Linux Go build/test/race, gofmt/vet, isolated CLI integration,
  standard SSH fixture, repeat flaky/concurrency cases. Optional macOS build
  and tests for upstream compatibility; Linux/Bash first for managed features.
  Manual approved Teleport/Duo/Docker smoke tests remain required. No private
  infrastructure credentials in public CI. Start CI now, not only after Phase 5.

Acceptance: clean tests, race fixes with regression evidence, predictable
resource cleanup, documented config, compatibility and upgrade behavior.

### Phase 6 — read-only remote filesystem (P1)

See filesystem plan M1. Introduce independent RemoteFilesystem abstraction;
do not repurpose OutputStorage. Shared managed context lease and generation
mandatory. Inline Bash/standard Linux tools, capability detection, bounded
base64 transfer, exact bytes/digest, structured stat/list/read/checksum/download,
local temporary destination and verified completion. No mandatory remote
installation or separate SSH connection. Special files and unsafe traversal
restricted; Linux/GNU tools first. Proposed 64 KiB download chunks, 1 MiB
inline file and 1000 listing entries; adjust after measurement.
Acceptance: binary, filename, permissions, range/limit, context, changed
file, cross-session, no sensitive transcript leakage tests.

### Phase 7 — safe remote modifications (P1)

See filesystem plan M2. Read-only default, explicit per-context write opt-in
(not a shell authorization boundary). Version-aware writes, create-only,
staged uploads, same-directory atomic replacement, checksum/metadata,
patch/diff/dry run, optional secure backups, cleanup and explicit unknown
outcomes. No recursive deletion initially. Document external writer race,
symlink/hardlink/path risks and metadata/durability limitations; require
stronger backend for guarantees unavailable to shell tools.
Acceptance: fixtures only, two-session conflict detection, interruption
before/after commit, binary integrity, metadata preservation and no partial
destination. No automatic retries of unknown writes.

### Phase 8 — bulk filesystem transfer (P1/P2)

See filesystem plan M3. Measure inline throughput/resource usage for
representative sizes. Evaluate pkg/sftp.NewClientPipe over clean binary stream
or temporary verified helper; avoid raw SFTP over cooked PTY. Separately
authenticated transfer does not inherit sudo/Docker; prove identity and
policy parity or decline. No remote daemon/inbound port by default. Require
verified cancellation, bounded memory, progress, integrity and cleanup.
Choose backend on proof of concept, no mandatory SFTP commitment.

### Phase 9 — native filesystem access (P2)

See filesystem plan M4. Prototype read-only FUSE/SSHFS-style mount and VS Code
FileSystemProvider; verify actual Cursor native file tools, indexing, editor,
ripgrep, Git and terminal behavior. Mount a scoped directory, pin session
instance/generation; unmount or fail closed on transition/disconnect/restart,
never expose parent filesystem. No allow_other or root-wide writable mounts
by default. Writable mounts require separate consistency/caching/metadata/
security tests; no POSIX completeness claim without supporting backend.
CLI sketch: shelli mount SESSION REMOTE_DIR LOCAL_DIR --read-only;
shelli mounts; shelli unmount MOUNT_ID.

### Phase 10 — agent integration and release readiness (P0 usability / P2 full integration)

Update Cursor rules alongside each implemented feature, not ahead of shipping.
Publish CLI examples, machine-readable schemas/error codes and profile discovery.
Extend existing MCP server for parity: deterministic exec, managed context,
enter/leave, tasks/output/input/cancel, daemon status and filesystem tools
as milestones ship. Shared daemon service, no bypass of guards via legacy MCP.
Explicit human approval for sensitive actions; never fake authorization or
bypass MFA. Test actual Cursor multi-session troubleshooting, long tasks,
file inspection/patch, context recovery and native access. Document install,
upgrade, rollback, security boundaries, limitations and supported platforms.
Optional brokered deployment with separate OS identities, session ownership,
delegated capabilities, scoped approvals, revocation and protected audit.
Do not introduce a network API or same-UID token scheme as a security boundary.
Maintain draft PR, small reviewable commits and automated regression gates;
merge/release only after review and evidence.

## 5. Cross-cutting acceptance matrix

| Area | Required regression |
|---|---|
| Compatibility | Existing unmanaged CLI/MCP, REPL/TUI, history |
| Lifecycle | Start/stop/restart/status, active protection, old upgrade, isolated cleanup |
| Context | Initial bind, wrong host/user, stale generation, sudo/Duo, Docker, unexpected exit |
| Concurrency | Same session serialized; same host independent sessions; shared file conflict |
| Tasks | Detach, wait, streaming, exit code, cancellation, timeout and unknown outcome |
| Protocol | Split/malformed markers, bounded buffers, binary encoding, cursor races, OSC handling |
| Filesystem | Exact bytes, weird paths, permissions, versioned writes, metadata, partial failures |
| Security | No raw bypass of managed operation locks, no secret payload in local history, recording respected |
| Native access | Mount invalidation, scoped read-only, stale handles, actual Cursor compatibility |
| CI | Unit/race/isolated local and SSH tests; approved manual Teleport/MFA tests |

Each milestone must include automated tests, documentation and observed results.
Use unique disposable sessions and mktemp fixture directories. Never stop the
user's active daemon during tests; isolate runtime via TMPDIR when needed.
Avoid production files/services and do not change container state except
authorized interactive entry. Remote privileged fixtures require approval.
Record exact branch/commit and test environment; don't claim tests passed
until actual output is available.

## 6. Design references and decisions

Accepted decisions are recorded in [docs/adr/](adr/).

Filesystem references (TRAMP, Cockpit, pkg/sftp, Midnight Commander, rclone,
VS Code virtual workspaces, SSHFS) are covered in the detailed filesystem plan
and earlier research. Use architectural lessons, review licensing before
copying code/dependencies; preserve MIT licensing. No permanent helper or
mount required for initial implementation. Select backend after measurement.

Immediate next work: validate Phase 3E/3F with Go, local and Teleport
managed-transition regressions, including expiry, recovery and audit. Real
Duo denial/timeout and distinct-UID tests remain outstanding. Then start
Phase 4 protocol and managed tasks. Start local CI early.
No filesystem writes, detached task promises or native mounts until their
prerequisites and acceptance gates pass.

Open decisions: readiness handshake across transports, generic transition
destination proof, task retention and output limits, version token semantics
and external-writer race handling, profile config format, Cursor mount/provider
support. Large-file transfer is decided in
[0008-separate-bulk-channel.md](adr/0008-separate-bulk-channel.md). Proposed interfaces and limits
are design targets, not final contracts. Update this roadmap as evidence
changes; link detailed design documents rather than duplicating them.

## Cumulative regression gate

Before Phase 4D: added the consolidated runner and branch CI workflow. See
[TESTING.md](TESTING.md). Phase 4C Go, local and Teleport tests passed on
2026-11-29; no sudo was requested by those tests. Runner execution validation
is pending. Every subsequent phase must extend the registered cumulative suite.
Real privileged release tests remain opt-in; hosted CI runs local/race only.

The initial sequential local runner passed all nine selected suites. The
runner now defaults to eight workers, with --jobs 1 available for diagnosis.
Remote suites require a successful bounded noninteractive SSH preflight;
privileged suites remain sequential. Parallel runner validation is pending.

Full parallel baseline on 2026-11-29: 17 suites passed, including Go race,
Teleport preflight, local/remote and both privileged transition suites, in
88.1s. Optional per-test skips may still exist. Phase 4D implementation now
adds guarded task interrupt and cooperative input, post-control verification,
quarantine on uncertain return, and cumulative normal/privileged regressions.
Phase 4D validation pending; generic raw interactive input, process-tree kill
and safe legacy terminal display are not implemented.

Phase 4E implements the private receive primitive and a synthetic diagnostic
probe, not remote filesystem APIs. Outbound file payload transport, multi-round
filesystem transactions, and comprehensive terminal sanitization remain pending.

### Phase 5 implementation sequence

- 5A: startup readiness, auth hints, bounded instance-pinned wait-and-bind,
  transport closure and launcher exit metadata. Full regression passed on 2026-12-04 (17 suites, 98.5s; checkout commit not independently verified).
- 5B: guarded stopped-session replacement with private history archive, instance-pinned stop/kill, bounded abandoned startup and disconnected launcher cleanup. Existing saved-ancestor recovery retained; no arbitrary rebind. Full regression passed 2026-12-04 (17 suites, 104.0s, commit d676525).
- 5C: reusable [connection profiles](CONNECTION-PROFILES.md) with strict private JSON, local/SSH/Teleport launchers, snapshot execution and privilege defaults, and guarded replacement. Validated at d79835c on 2026-12-04 (17 suites, 118.8s).
- 5D: [daemon version, configuration and diagnostics](DAEMON-CONFIGURATION.md): private startup JSON, effective settings and binary identity, read-only doctor, restart preflight and explicit apply. Validated at 0c86e7b on 2026-12-04 (17 suites, 143.8s).
- 5E: [terminal display safety and bounded history retention](HISTORY-RETENTION.md), journaled file compaction, cursor-loss accounting, and non-destructive archive budgets. Full regression passed on 2026-12-09 (17 suites, 94.6s; checkout reported up to date at 0bdafd9).
- 5F: [operation policies and audit improvements](OPERATION-POLICY.md): daemon API admission ceilings, optional restrictions, private bounded audit rotation, strict admission failure latch. Validated at 844573a on 2026-12-09 (17 suites, 97.9s).

Phase 5A deliberately does not infer network health from an open PTY,
automatically authenticate/reconnect, or terminate a timed-out launcher.

Phase 5B intentionally retains the existing stopped TTL policy, does not
promise remote process-tree termination, and does not add a general archive
restore or reader-pinning API. Archive retention and disk limits remain Phase 5E work.

Phase 6 / M1 initial read-only filesystem implementation: see
[REMOTE-FILESYSTEM.md](REMOTE-FILESYSTEM.md). Capabilities, stat, ls, read,
checksum and locally staged verified downloads implemented over the private
machine channel. Validated at 4c2d954 on 2026-12-09 (17 suites, 113.6s), including Ubuntu GNU provider compatibility. No remote filesystem writes yet.

Phase 7A: [private outbound protocol and write grants](FILESYSTEM-WRITES.md).
Validated at 0b41199 on 2026-12-09 (17 suites, 112.9s).
Phase 7B implements bounded staged create-only and conditional replacement
with explicit grants, private transfer and a restrictive metadata subset;
full regression pending. Phase 7C broader metadata/conflict coverage, 7D
patch/diff remain pending.

### Transport gate before 7C/7D

[Raw PTY machine transport](RAW-MACHINE-TRANSPORT.md): T1 negotiated
raw-mode diagnostic implemented, validation pending. T2 production
protocol and failure containment, T3 filesystem backend migration,
T4 scale benchmarks and editor integration follow the validation gates.
Phase 7B inline writes are still unvalidated after the frame-size and
syntax corrections. Do not silently switch existing filesystem APIs to
raw transport or accept arbitrary outbound payloads in T1.

T1/7B initial combined validation at da02c9d: 16/17 suites passed;
local/Teleport/sudo raw and write tests passed. Docker raw diagnostic
failed before Docker write tests. Per-exec detach reservation correction
committed; full validation pending. T2 must address arbitrary-data
relay safety, not assume a raw terminal removes Docker escape handling.

T1 and Phase 7B validated at 80f91d4 (2026-12-09, 17/17, 134.3s).
T2A relay-safe armored multi-packet diagnostic implemented, validation pending.
T2B failure containment/structured operations, T3 filesystem migration and T4
bulk benchmarks remain pending. See RAW-MACHINE-TRANSPORT.md.

T2A validated at c47ed32 (2026-12-09, 17/17, 135.6s). T2B foreground worker-failure containment, fixed echo/hash operations and planned packet-boundary cancellation implemented; regression pending. Local disposable PTY worker-kill experiment passed. Live cancellation and remote failure-cleanup guarantees remain separate validation work before production filesystem migration.

T2B validated at c664bb8 (2026-12-09, 17/17, 150.5s). T2C live pinned stream cancellation, acknowledged progress metadata and fail-stop local launcher lifecycle implemented; regression pending. Status is in-memory, cancellation is boundary-based, remote process cleanup after transport loss is not guaranteed. T3 filesystem migration is the next gate if this regression passes.

T2C validated at 4869905 (2026-12-09, 17/17, 144.7s). T3A explicit armored read-only filesystem transport implemented, validation pending. Inline remains default; same metadata/version semantics and read limits. T3B staged write migration and T4 bulk transfer follow the validation gates.

T3A validated at 1ec42bb (2026-12-09, 17/17, 163.8s). T3B explicit armored staged write migration implemented, validation pending. Same write grants, atomic publication and metadata policy, 4 KiB maximum, one armored append packet. Existing inline remains default. T4 persistent transactions/bulk transfers and benchmarks follow.

T3B validated at 42e2d9f (2026-12-09, 17/17, 183.9s). T4A persistent armored staged-write transaction implemented: independently digest-pinned manifest, one foreground helper, separate grant-gated mutation triggers, aggregate receipt digest and terminal/context restoration. Validation pending. T4B larger transfers and benchmarks follow; 7C/7D metadata/patch gates remain pending.

T4A validated at 6340cb7 (2026-12-09, 17/17, 184.0s). T4B1 raises armored writes to 1 MiB using 32 KiB digest-pinned packets, retains inline 4 KiB cap and existing metadata/authorization/commit guarantees. Validation pending; persistent downloads and larger streaming local API remain separate gates.

T4B1 validated at e57b837 (2026-12-09, 17/17, 199.9s). T4B2 persistent armored download validated at 59bdaf1 (2026-12-09, 17/17, 205.3s). T4B3 streams armored download and upload one acknowledged chunk at a time; the final socket message is a receipt without file bytes. The 1 MiB cap remains. Full-suite validation of T4B3 is still outstanding.
