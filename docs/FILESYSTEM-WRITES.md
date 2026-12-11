# Phase 7A: private outbound protocol and write admission grants

Phase 6 was validated on 2026-12-09 at 4c2d954: 17 suites passed,
zero failed/skipped, 113.6 seconds. Phase 7A implements prerequisites
for staged writes; **no remote file creation or replacement API yet**.

## Outbound binary diagnostic

    shelli machine upload-probe SESSION --from ./fixture.bin --json

The probe reads a regular local file of at most 4096 bytes and passes
its bytes to the remote Bash decoder in private rounds of at most 768
decoded bytes. All rounds run under one session lease and deadline.
Before dispatch the daemon checks every encoded command against the
3500-byte PTY frame limit. Each round has a fresh nonce, exact same-frame
guard, canonical base64, length and digest checks; the daemon checks
the decoded response against that round's original bytes. A final
private context probe verifies shell return. The client independently
verifies the combined result. CLI JSON exposes size/digest/identity,
not the bytes (data_base64 is null). This is an in-memory round trip,
not a remote upload to a path. No file is created remotely.

The diagnostic accepts --expect-host, --expect-user, --expect-context,
and an optional paired --expect-instance and --expect-generation.
Timeout 1–30 seconds applies to the whole operation. Capacity, audit
admission, and privilege checks still apply. No automatic retry.
Uncertain framing keeps private suppression latched and quarantines
the session. Verified producer errors fail without returning data.
Payloads are omitted from ordinary terminal history and local audit;
external transport/session recording may still record them. Do not
bypass recording policies. Only use disposable nonsensitive fixtures.

## Temporary filesystem API write grant

Default policy is deny. A deliberate startup configuration may allow
future filesystem write grants:

    {"policy":{"allow_filesystem_writes":true}}

This option does not itself grant any session write access. Inspect
the bound context using context SESSION --json. Explicitly pass its
instance_id, generation and token:

    shelli fs grant-write SESSION --expect-instance INSTANCE \
      --expect-generation GENERATION --expect-context TOKEN --ttl 300

Use the same pins with fs revoke-write SESSION to revoke. The default
grant lifetime is 300 seconds, allowed range 1–900 seconds. It is
shortened if an elevated ancestor has an earlier absolute deadline.
The grant is local API state, not a remote operation, and requires an
idle healthy bound context with its expected prompt already observed.
The next mutation API must independently verify the actual remote
context at dispatch and check authorization again before commit.

A grant is scoped to the current session instance and generation,
never inherited by a child or restored on leave. Expiration, privilege
expiry, uncertainty, and transport closure invalidate it. It is not
persisted across daemon restart or session replacement. No silent
renewal: an active grant must be explicitly revoked before another
grant. Strict audit requires durable admission recording before grant.
Revocation remains available with exact pins even if audit has failed.

Context JSON exposes filesystem_write_granted and, if active,
filesystem_write_grant_until. Policy is visible in daemon status.
Grant/revoke is available only through explicit CLI/RPC. Same-UID
processes can request grants if the daemon policy allows them; this
is not an independent human authentication mechanism or OS security
boundary. The agent must not grant itself permission or bypass denial.

## Next gate: staged create and replace

Implement same-directory private staging and explicit create-only or
version-checked replacement under one verified lease. Check grant,
context, staged digest, metadata, and external-writer conflict again
before publication. No implicit elevation, overwrite, retries, remote
directory recursion, or arbitrary cleanup. Preserve required metadata
or reject. Race-safe containment and true compare-and-swap against
noncooperating writers are not promised by shell-level checks.

Phase 7A validated at 0b41199 on 2026-12-09 (17 suites, 112.9s). Existing machine fixtures exercise
outbound round trips across local, Teleport, sudo and Docker; unit
tests cover chunk boundaries, pin validation, default deny and grant
invalidation. Lifecycle integration tests exercise configured grants,
revocation, no renewal, transition invalidation and expiration.

### Phase 7A transport correction

Initial full regression at d43ea27 passed 16/17 suites; the privileged
sudo upload probe failed with uncertain completion. Authentication,
cooperative task control, local/remote upload probes and Go/race tests
passed. The old private command writer used a single nonblocking write,
which could fail on PTY backpressure or a short write. The new writer
uses bounded 512-byte attempts under the same exclusive lease, advances
only by the kernel-accepted count, and permits the PTY reader to drain
between attempts. Zero-progress retries are bounded by the original
operation deadline. No full command or accepted prefix is replayed.
Fatal write errors, lost context and timeouts still quarantine the
session; private capture stays latched. Task-control writes retain their
existing one-shot behavior. Round number and fixed transport/lease
errors are returned on uncertain completion without dumping the frame.
Short-write/backpressure unit tests added. Actual sudo failure cause was not independently established; the full regression passed after the correction at 0b41199.

## Phase 7B — staged write MVP (validation pending)

After granting write access, explicitly create a previously absent file:

    shelli fs write SESSION /absolute/path --from ./source --create \
      --expect-instance INSTANCE --expect-generation GENERATION --expect-context TOKEN

For replacement, omit --create and provide both the metadata version from
fs stat and SHA-256 from fs checksum, captured in the same context:

    shelli fs write SESSION /absolute/path --from ./source \
      --expect-instance INSTANCE --expect-generation GENERATION --expect-context TOKEN \
      --expect-version VERSION --expect-sha256 OLD_SHA256 --json

Revoke the grant after use. Never self-grant or automatically retry a write.
The daemon admits one write transaction at a time across sessions and holds
one private exclusive session lease from capability probe through staging,
publication and final verified shell return. It checks the grant on every
mutation dispatch, including continuation of a partial PTY write, and performs
another admission audit immediately before the commit round. Revocation after
the complete commit command is dispatched cannot recall it. No file contents,
paths or encoded payloads enter ordinary Shelli terminal history or audit;
external transport recordings and remote shell/process memory may contain them.

The new write backend requires Linux, Python 3 with standard-library Linux
filesystem functions, and the existing machine protocol tools including GNU
stat. No remote dependency installation or persistent helper is performed.
Constant daemon-owned Python source is compressed solely to fit the existing
physical frame limit, and data/path arguments are base64 or literal quoted.
The first backend deliberately supports ext2/ext3/ext4 (GNU ext2/ext3 label),
XFS, Btrfs, tmpfs, overlayfs and ZFS only. Other or unknown filesystems fail
closed. Maximum new content 4096 bytes; 384-byte outbound chunks; total
operation deadline 1–30 seconds subject to daemon policy; effective path length
may be less than the 512-byte API maximum because of the 3500-byte frame cap.

Each round reopens the destination parent through directory descriptors with
O_NOFOLLOW, checks the parent and stage device/inode pins, and does not resolve
symlink ancestors. The stage is a random exclusive .shelli-stage-OPERATION_ID
file in the destination directory with mode 0600. Appends verify exact size
progress; commit checks the complete stage length and SHA-256, syncs the file,
and uses hard-link publication for create-only (never overwrite) or same-dir
rename for replacement, then syncs the parent directory. Existing destination
metadata and content are rechecked immediately before replacement. Replacement
is limited to a regular file with one link. The published file keeps that
file's owner, group, and permission bits. Create still uses mode 0600.
Symlinks, hard links, special files, extended attributes, and ACLs are
rejected rather than silently discarded. If the owner or group cannot be
applied, the destination is left unchanged. Timestamps and inode change on
successful replacement.

The API is not a filesystem security boundary. Use trusted parent directories;
other same-UID processes or noncooperating writers can race final name checks
and publication. No true external-writer CAS or adversarial directory guarantee.
Parent directory moves, mount changes, immutable flags, process crashes, and
filesystem-specific durability semantics are not eliminated. A confirmed
pre-publication rejection triggers removal of only the pinned staging inode
while the original context is verifiable. On ambiguous delivery, publication,
cleanup or final return, quarantine and report OUTCOME_UNKNOWN, with operation
ID and possible stage pathname when available. Do not automatically delete an
unverified stage or retry. Inspect the destination and the named stage in the
original authorized context. A daemon response loss also means unknown outcome.
A verified receipt means the stage was published and synced, not that no
external process can subsequently change it.

Full validation pending: actual helper, frame size, private create/replace,
wrong old digest, stale version, grant denial/revocation, no-overwrite,
unsupported metadata, stage cleanup, local/Teleport/sudo/Docker fixture tests.
No patch, delete, chmod, chown or directory mutation APIs are added.

### Phase 7B frame-size correction

Initial validation at 4201e61: 12 suites passed, five failed. Both Go
suites passed the actual filesystem helper but measured a 3564-byte
replacement frame, exceeding the 3500-byte physical line limit. All
three failed integration suites rejected replacement at the same
preflight limit. Create-only and replacement now use separate commit
scripts, with the replacement metadata/digest checks and publication
still in one command. The helper uses best compression; only nonempty
arguments in a strict ASCII literal-word alphabet omit nested quoting.
Other arguments retain byte-exact Bash quoting. The frame limit is
unchanged. Preflight now names the over-budget round and byte count.
Regression checks cover a 31-byte path and 101-byte path with a realistic
Teleport guard and worst-case decimal device/inode identities; negative
integration assertions require the actual conflict or policy denial.
An isolated Go 1.23 frame calculation using the revised code measured
3377 and 3470 bytes respectively for replacement. Full Go 1.25 and
local/remote/privileged runtime validation remain pending.

At da02c9d the targeted filesystem tests and local/Teleport/sudo staged
write integration passed. Docker staged writes were not reached because
T1 raw diagnostics failed earlier in the privileged Docker context.
Full validation is still pending; see [raw transport](RAW-MACHINE-TRANSPORT.md).

Phase 7B fully validated at 80f91d4 (17/17 suites, 134.3s, 2026-12-09).
The inline write API remains unchanged while the T2 armored helper is validated.

## T3B explicit armored write transport

Select `--backend armored-pty-v2` on `fs write`; `inline-gnu` remains the default. Both backends require the same explicit grant, exact context pins and create/replacement expectations. Armored sends the daemon-owned pinned producer in a bounded protocol packet and uses a single append for up to 4096 bytes, removing the physical command-line limit on the producer. Each round retains the transaction lease and verifies terminal restoration. Both return the selected backend in the write receipt. Authorization is checked for each accepted portion of a mutation request; known grant loss before admission can clean up the pinned stage, while uncertainty stops the armored launcher and requires manual inspection in a verified original context. No replay or fallback. The 4 KiB cap and 0600 owned-file metadata policy are intentionally unchanged. This is transport migration, not an expanded write permission or bulk-transfer API. Validation pending.

T4A retains the armored-pty-v2 backend selection but uses one foreground helper for the entire staged write. The daemon independently pins an inert manifest of fixed operation argv and separately dispatches stage, append, commit and cleanup triggers. Every mutation trigger retains the existing per-partial-write grant checks; commit retains the audit gate. Verified close covers the manifest and all receipt digests. The 4 KiB cap, metadata restrictions, default inline backend and OUTCOME_UNKNOWN semantics are unchanged. Validation pending.

## T4B1 write size limits (supersedes earlier 4 KiB armored limit)

Inline remains 4096 bytes, armored-pty-v2 now supports 1048576 bytes with 32768-byte data chunks and separately pinned per-chunk hashes. The CLI selects a 120s overall deadline for armored writes over 4 KiB unless --timeout is supplied (maximum 120s; inline maximum 30s). All existing exact pins, grants, audit, staging and replacement checks remain; no automatic retry. File data is bounded and buffered in local JSON API; the remote append child still receives encoded bytes in argv. No arbitrary-size or confidential-transfer guarantee. Validation pending.
