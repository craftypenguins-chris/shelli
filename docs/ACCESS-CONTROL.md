# Access control and security model

Status: Phase 3C local and Teleport regressions passed; distinct-UID test pending.
This is not a multi-user authorization broker or an agent sandbox.

## Default private daemon

- One local effective UID per daemon and runtime directory.
- Unix socket only; no network listener.
- Runtime path remains `$TMPDIR/shelli-<effective UID>` (normally /tmp)
  for compatibility with existing daemons and stored sessions.
- Runtime and data directories must be real, owned by the daemon UID, mode
  0700. Reject insecure existing directories instead of silently chmodding
  or adopting them. Parent chains must be owned by root or the effective UID;
  shared writable parents must be sticky. Trusted system directory aliases
  are allowed, but the private directory itself cannot be a symlink.
- New socket mode 0600; client validates directory, socket type and owner
  before connecting. Server does not unlink a non-socket or a live socket.
  A legacy socket with different mode can be reached for same-UID upgrades
  inside a validated private directory.
- On Linux, both endpoints verify kernel SO_PEERCRED UID, including
  daemon status/shutdown and legacy upgrade. Requests from a different UID
  are rejected before JSON decoding. Non-Linux builds currently rely on
  filesystem permissions and ownership; peer credential parity is planned.
- Daemon lock, output, metadata and optional log files must be single-link
  regular files, owner UID, mode 0600. No symlinks or hard links. Validate
  before truncation. Reject unsafe existing history at startup.
- Do not trust same-UID applications to be independent principals. Root and
  arbitrary code running as the daemon UID can control its sessions. This is
  ordinary OS-account isolation, not an isolation boundary within one UID.

## Upgrade and diagnostics

First stop/restart the current daemon only after coordinating active sessions.
Use `shelli daemon restart --force` only if losing live sessions is intended.
The hardened client can reach an older same-user daemon inside the private
runtime directory. A configuration with unsafe ownership, permissions,
symlinks or malformed history now fails closed.

Inspect a rejected path before deciding how to repair it; never chmod/chown
or delete an unknown directory or link in /tmp just to make Shelli start.
Only after verifying that the inode is a legitimate owned file/directory,
set private permissions if appropriate. Older optional --log-file files
may have mode 0644; use a new private log path or deliberately repair the
verified regular single-link file. Do not delete history automatically.
Foreground `shelli daemon` prints startup diagnostics.

XDG_RUNTIME_DIR migration is deferred until an explicit migration/selection
design exists; do not silently create a second daemon or abandon old history.

## Tests

Run `go test ./...` and `go build -o shelli .`.
`go test ./internal/daemon -run 'TestPrivate|TestFileStorageRejectsUnsafeHistory|TestDaemonRejectsDifferentUID' -v`
exercises insecure directories, aliases, permissions, unsafe inode rejection,
socket mode, same-UID access, and non-socket preservation. The distinct-UID
test runs only on Linux when the test process is root and python3 is present;
otherwise it skips. Do not run the whole suite as root merely to force this
test on a production host. Use isolated CI or a dedicated test environment.
Also run `bash tests/daemon-lifecycle.sh`, `bash tests/managed-context.sh`,
and the approved Teleport managed-context test after updating the daemon.
No live remote files or other users' daemons should be touched.

## Planned access-control work

1. Controlled enter/leave (validated on Teleport with observed Duo approval): explicit human-approved elevated transitions,
   verify source and destination under the per-session lease. No automatic
   MFA, no raw-input bypass, no implicit escalation.
2. Expiring elevated authorization (implemented, validation pending): sudo
   and Docker default to 30m lifetime and 10m idle, inherited by descendants.
   Deny new operations on expiry; do not silently return to another context.
   Explicit verified leave or session closure is required. Expiry does not
   cancel admitted work or revoke OS permissions. No automatic renewal.
3. Structured audit events (initial implementation, validation pending): identity, session
   instance/generation, operation type, result, transitions, denials,
   lifecycle and filesystem modifications. Avoid secret input, file payloads
   and raw commands by default; retention/permissions and external Teleport
   recording policy must be respected. Same-UID logs are not tamper-proof.
4. Restricted profile capabilities: observe, execute, input, transition,
   task control, filesystem read/write/mount, session/lifecycle operations.
   Explicit policy denies must be checked in the daemon for every CLI/MCP
   operation. A user with arbitrary remote exec can perform filesystem or
   privilege operations via the shell; application flags are not a sandbox.
5. Optional brokered mode: separate OS identities for human admin, agent
   and broker, kernel-authenticated connections, distinct session ownership
   and delegated capabilities, scoped approval bound to operation/identity/
   session instance/generation/expiry, revocation, least privilege and
   protected audit. Agent must not be able to read broker credential files
   or bypass broker via OS/process access. No shared-UID token scheme as
   a substitute for OS isolation. No network API unless separately designed
   and threat-modeled. Broker mode is optional and not implemented.

Security limitations: local root, the same UID, compromised remote shells,
arbitrary commands, and external session recording are outside the private
daemon's isolation guarantee. The implementation validates private paths
and opened files but does not claim a general sandbox for arbitrary untrusted
mounts/filesystems or a race-proof multi-user broker.

The initial audit file is security-audit.jsonl (0600), stored in the runtime
directory. Audit failure is surfaced via daemon status --json. Audit writes
are best effort, not a fail-closed service. Rotation and complete event
coverage remain planned. See AGENT-EXECUTION.md for policy and recovery.
