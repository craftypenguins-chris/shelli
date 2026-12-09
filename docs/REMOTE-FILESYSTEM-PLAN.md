# Remote filesystem architecture and implementation plan

Project-wide sequencing and status: [Master development roadmap](DEVELOPMENT-ROADMAP.md).

Status: initial M1 read-only implementation committed; full regression pending. See [REMOTE-FILESYSTEM.md](REMOTE-FILESYSTEM.md) for actual API and limits. Remaining sections are historical design proposals unless explicitly validated. Linux/Bash first. This document is a design
baseline for the feature/agent-execution branch, not a description of shipped APIs.

## Objective and non-goals

Give Cursor and other agents reliable remote file operations through the same
authenticated execution context as Shelli commands. Support ordinary SSH,
Teleport (including interactive Duo approval), nested sudo shells and Docker.
Preserve existing unmanaged sessions. Multiple sessions on one host must have
independent locks and identity, but may share files.

No permanent remote service, new inbound port, separate credential store, or
mandatory SFTP for the initial release. No implicit elevation, automatic MFA
responses, or automatic acceptance of a new context. Do not copy external
project code without checking license compatibility with Shelli's MIT license.

## Current implementation and constraints

See internal/daemon/agent_exec.go, storage.go, cmd/context.go and
docs/AGENT-EXECUTION.md. Current framed Bash execution uses a random begin/end
marker, explicit host/user/context checks, a 3500-byte encoded command line
limit, merged stdout/stderr, whole-history reads, 50ms polling and a maximum
3600-second timeout. OutputStorage is local terminal history, not remote files.
A timed-out session is quarantined for framed execution. Raw output and echoed
input can contain control characters and sensitive data. Existing named
cursors have a known size/read race. No filesystem RPC or managed context yet.

## Architecture

CLI and MCP -> daemon filesystem service -> verified session lease ->
backend -> remote filesystem. Future mount/editor integrations use the same
service. Separate RemoteFilesystem from OutputStorage. Backend methods accept
context.Context and structured requests, not interpolated shell commands.
Use explicit capabilities and typed errors; do not silently downgrade or switch
to another user, host, namespace, or transport.

Proposed packages:
- internal/daemon: managed context state, operation leases, protocol actions.
- internal/remotefs: request/result types, backend interface, service, policies.
- internal/remotefs/inline: Bash command construction and bounded encoding.
- internal/remotefs/sftp: optional clean-stream adapter (later).
- cmd/fs.go and subcommands: CLI, local file I/O and structured output.
- internal/mcp: filesystem tools calling the same daemon service (later).
- tests/filesystem.sh: disposable integration fixtures.

Proposed backend operations: Stat/Lstat, ReadDir, ReadRange, Search, Checksum,
StageWrite, CommitWrite, AbortWrite, Mkdir, Rename, Remove. Add capabilities
and streaming APIs incrementally; do not commit to POSIX completeness yet.
The client should handle local source/destination paths itself, rather than
asking the daemon to open arbitrary local files.

## M0: managed sessions and protocol hardening (prerequisite)

- create --guarded --expect-host HOST --expect-user USER; separate explicit
  readiness/bind after login with human-reviewed identity. Reject operations
  until bound. Store verified token and a generation/epoch per session.
- enter/leave own transitions, verify child and exact parent, invalidate
  outstanding file handles and requests on context change. Unexpected context
  or loss of framing quarantines the session until explicit recovery.
- Every operation acquires an exclusive per-session lease, validates current
  context in the same framed command as the operation, and releases only when
  completion is known. No shared lock across hosts or unrelated sessions.
- Raw send, legacy exec and competing mutation of PTY/storage (clear, resize
  where unsafe, etc.) must not interfere with managed operations. Keep old
  behavior for unmanaged sessions. Do not treat this as a security boundary
  against arbitrary trusted-shell commands or a compromised remote host.
- Separate machine payloads from echoed commands, diagnostics and terminal
  history; bounded incremental frame parsing, no rescanning full history,
  atomic read cursor snapshots, limits on payloads and requests. Do not
  claim stdout/stderr separation unless protocol actually provides it.
- Prevent remote file contents and encoded upload bytes from being retained
  in normal output history, debug logs or MCP diagnostics. Machine frames
  must be routed before storage; suppress/handle terminal echo and verify
  leakage tests. Teleport/session recording outside Shelli may still record
  payloads; document that limitation. Do not bypass recording policies.
- Integrate with task/streaming work: filesystem operations return busy if
  the same PTY is occupied; separate guarded sessions can operate concurrently.
- Unit and integration tests for identity mismatch, stale generation,
  unexpected shell exit, timeout, cross-session isolation and raw bypass.

Phase 4E now introduces a guarded, bounded receive primitive with a synthetic
machine probe. The entire private exchange, including echo, is excluded from
Shelli terminal history; uncertain completion keeps suppression latched until
session destruction. The receive primitive uses canonical base64, exact byte
length and SHA-256, with a 64 KiB limit. Upload transport and multi-step
filesystem leases remain to be implemented before filesystem writes.

Exit gate: all existing tests plus managed-session and protocol tests pass.
No filesystem writes until this gate and M1 are validated.

## M1: read-only inline filesystem MVP

CLI (all proposed):
    shelli fs capabilities SESSION --json
    shelli fs stat SESSION /etc/os-release --json
    shelli fs ls SESSION /etc --json
    shelli fs read SESSION /etc/os-release
    shelli fs read SESSION /var/log/syslog --offset 0 --length 4096
    shelli fs checksum SESSION /etc/os-release
    shelli fs download SESSION /etc/os-release ./os-release

Linux GNU tools first: Bash, stat, find, head/dd, base64, sha256sum, mktemp;
probe actual option support per bound context, not just executable names.
Fail UNSUPPORTED on incompatible BusyBox/minimal images until tested.
Use LC_ALL=C; pass shell-quoted literal absolute paths and -- separators.
Never parse ls output. Use length-prefixed or NUL-delimited metadata encoded
as base64, parse locally. Preserve non-UTF8 names as bytes/base64 in JSON;
human output escapes controls. Reject NUL in paths. No implicit expansion,
globs, or local path resolution. Read-only initially; regular files only
for content, reject devices, FIFOs, sockets, proc/sys pseudo-files and other
unsafe special paths by default; explicit symlink policy (lstat and report;
no content traversal by default; path checks are best effort in shell backend,
not a containment boundary). Bounded listings and byte range reads; no
automatic recursive traversal. Remote symlink/race-safe path resolution
requires a stronger backend before claiming containment.

Start with bounded range reads (e.g. 64 KiB decoded each, 1 MiB max inline
file for MVP, 1000 directory entries, 30s per operation; tunable after
measurements). Encode remote bytes with base64, decode locally only after
complete frame and successful status. Verify byte counts, digest for full
downloads; use consistent remote version metadata before/after chunks and
reject changed files. Do not promise a snapshot of files modified in place.
Write downloads to local temp file then rename only after verification;
no partial file presented as complete. No binary on terminal stdout by
default; raw/download explicit.

Example JSON: path, type, size, mode, uid, gid, mtime_ns where supported,
version, sha256 when available, context_generation, backend; content_base64
for binary read. Distinguish EOF from missing/truncated response. Structured
errors: NOT_READY, BUSY, CONTEXT_MISMATCH, PERMISSION_DENIED, NOT_FOUND,
UNSUPPORTED, INVALID_PATH, TOO_LARGE, CONFLICT, INTEGRITY, TIMEOUT,
OUTCOME_UNKNOWN. Errors must not imply a write did not occur unless proven.

Exit gate: exact byte round trips for empty files, NULs, CRLF, all byte values,
UTF-8 and weird filenames; local/SSH/Teleport/root/Docker access as authorized;
permissions, size limits, special files, changed files, and no transcript leakage.

## M2: safe file modification

Default filesystem policy read-only; explicit per-context read-write opt-in.
This is a filesystem API policy, not a restriction on arbitrary shell commands.
No implicit elevation. Version is an opaque token tied to verified context,
path and file identity/content/metadata (including SHA-256); distinguish absent
file. Do not rely on hash alone to detect replaced inode or metadata changes.

    shelli fs write SESSION /path/file --from ./file --expect-version TOKEN
    shelli fs write SESSION /path/new --from ./file --create
    shelli fs diff SESSION /path/file ./file
    shelli fs patch SESSION /path/file --patch-file ./change.diff --expect-version TOKEN
    shelli fs mkdir SESSION /path/newdir

Use staged writes in target directory with mode 0600 and unique name. For
initial upload, bounded base64 chunks sized below the existing encoded line
limit (derive from actual wire length; start <= 1 KiB decoded); lease covers
all stages and commit. Validate each chunk, length and total digest; no
untrusted path or payload evaluation. Recheck context on each phase.
Keep existing destination untouched until commit. Detect conflicts immediately
before replacement, then use same-directory atomic rename. Atomic visibility
is not a true compare-and-swap: serialize Shelli writers, use cooperative
remote lock if appropriate, and explicitly document remaining race with
external noncooperating writers. True race-safe conditional replace is not
promised. Create-only must use no-replace semantics or fail unsupported.
Preserve required owner/mode, ACL/xattrs/SELinux labels where supported; fail
closed if cannot preserve relevant metadata. Reject symlink destinations,
hard links, nonregular files and unsupported metadata by default. Shell-only
path race mitigations are best effort; do not claim hostile-directory safety.
Use stronger helper/backend for safe privileged writes in untrusted directories.
Do not silently change link semantics. Optional explicit backup with secure
permissions and retention. fsync file and parent directory where supported;
distinguish atomic visibility from crash durability.
Patch is computed on a verified local copy and committed through the same
write path; dry run produces diff without remote modification. No shell
evaluation of patch contents. Cleanup only known staged temp files; if
context uncertain, report path/operation ID and require explicit recovery.
Do not replay unknown writes automatically; inspect version/digest first.
Defer recursive delete, chmod/chown and rename until separately tested;
delete requires explicit opt-in, expected version, no recursion by default.

Exit gate: conflict tests across two sessions; malformed inputs, metadata
preservation, no partial replacement on failures, disconnect before/after
commit, existing/new files and cleanup; sudo/root/container tests only in
dedicated temporary directories. Document exact atomicity limits.

## M3: scalable transfer and task integration

Inline remains universal fallback for small files; never silently switch
execution identity. Use incremental protocol parsing and bounded streams,
backpressure, progress, cancellation, operation IDs and verified terminal
recovery. Measure 1 MiB/10 MiB/100 MiB transfers, CPU/memory, wire overhead,
latency and transcript retention. Base64 adds about 33% before other overhead.
Do not scale via repeated whole-history scans. Explore a temporary helper
only if measured inline performance or safe file semantics require it; no
persistent service, verify helper version/integrity and clean up.

Prototype pkg/sftp.NewClientPipe against a clean non-PTY byte stream first.
A separately authenticated SFTP connection may have different identity and
audit policy; explicitly establish and verify its context (host identity,
UID, namespace, channel lifetime), never assume it inherits existing sudo
or Docker. For nested contexts consider a dedicated verified shell-side
helper/channel, subject to Teleport policy and explicit authorization.
Do not run raw SFTP packets through current cooked PTY. If an encoded PTY
tunnel is explored, negotiate mode, delimit protocol, handle echo/noise,
restore terminal state, and quarantine on uncertain recovery.
Do not bypass security controls; if separate transport is forbidden or
cannot prove equivalent identity, stay inline or report unsupported.

Exit gate: benchmark and integrity tests, policy parity, cancellation,
connection loss and bounded memory. Choose bulk backend based on results;
SFTP is an option, not a commitment.

## M4: Cursor / MCP and native filesystem access

Expose fs_stat, fs_list, fs_read, fs_search, fs_write, fs_download/upload
as appropriate with structured schemas and the same context checks; document
safe use and limit returned data. Add server-side grep/find with explicit
scope/limits, no recursive traversal by default. Update Cursor rules.
Prototype read-only VS Code FileSystemProvider (shelli://session/path)
and Linux FUSE/SSHFS-style mount. Verify actual Cursor agent, editor, ripgrep,
indexer, Git and terminal behavior; a virtual editor workspace may not
support native agent tools. Mounts pin session ID and context generation;
invalidate/unmount on transition, daemon stop or mismatch; do not repoint
to a parent shell or recreated session. No allow_other by default; mount
specific directory, read-only first; no root-wide writable mount. Use
bounded caching and timeouts; avoid write-back cache until consistency,
locking and crash behavior are tested. Mounted operations cannot safely
promise POSIX semantics from bounded shell commands alone; use capable
backend and advertise limitations. Writable mount only after separate
approval and tests; mounting cannot require an MFA response for each syscall.

Exit gate: working Cursor proof of concept, read/edit/search against fixtures,
verified mount invalidation, no stale writes, cleanup on disconnect.

## Automated validation strategy

Go tests for protocol parsing, quoting, path encoding, limits, typed errors,
version and transfer logic; run go test ./... and go test -race ./... on Linux.
Bash CLI tests use isolated TMPDIR and unique sessions; never stop user's
daemon or modify production files. Test local Bash, localhost SSH, approved
Teleport ordinary user, Duo-approved sudo, Docker shell and two independent
sessions to same host. Remote fixtures exclusively mktemp directories;
verify context before cleanup. Cover stale context after unexpected child
exit, same-host different context, busy PTY, concurrent writers, symlink and
hardlink, spaces/newlines/non-UTF8 names, binary, empty files, truncation,
partial upload, missing tools, read-only and permission denied, interrupted
transport, malformed frames and no sensitive payload in local history.
Local CI required before merge; manual authorized Teleport test recorded
with exact version and results. Benchmark on representative dev target.

## References and decision record

- GNU TRAMP manual: https://www.gnu.org/software/tramp/tramp-emacs.html
- TRAMP external methods: https://www.gnu.org/software/emacs/manual/html_node/tramp/External-methods.html
- Cockpit file API: https://docs.cockpit-project.org/cockpit-guide/364/guide/api-base1.html
- Cockpit protocol: https://github.com/cockpit-project/cockpit/blob/main/doc/protocol.md
- Go SFTP: https://pkg.go.dev/github.com/pkg/sftp
- VS Code virtual workspace: https://code.visualstudio.com/api/extension-guides/virtual-workspaces
- SSHFS: https://github.com/libfuse/sshfs

Use design ideas, not copied GPL source; review dependency licenses and versions
before adoption. Initial scope: Linux, guarded Bash, no remote installation,
read-only inline. Safe writes next, scalable transfer and mount after evidence.
Limits and command spelling are proposed defaults, subject to validation.
No implementation, benchmarks or transport proof of concept have been done
under this design yet.

M1 implementation uses 60 KiB ranges to leave metadata room within the 64 KiB
private envelope, a 1 MiB file limit, and 1000-entry nonrecursive listings.
Downloads pin instance/generation/version between independently leased ranges
and verify full SHA-256 before local no-overwrite publication. Multi-round
exclusive leases, actual race-safe remote resolution, writes, bulk transports
and mounts remain future work. Phase 5F full regression passed at 844573a.

## Transport revision (2026-12-09)

The 3500-byte inline frame limit is a practical barrier for growing
filesystem helpers and bulk operations. See [raw transport plan](RAW-MACHINE-TRANSPORT.md)
for T1–T4, prioritized before Phase 7C/7D. T1 is a disposable diagnostic
only; no filesystem APIs migrated, no raw arbitrary-data support yet.
