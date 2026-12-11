# Read-only remote filesystem (Phase 6 / M1)

This initial GNU/Linux backend uses the existing verified Bash session
and private machine protocol. No new remote connection, installation,
remote helper file, or implicit privilege escalation is used.

## Commands

    shelli fs capabilities SESSION --json
    shelli fs stat SESSION /etc/os-release --json
    shelli fs ls SESSION /etc --json
    shelli fs read SESSION /etc/os-release --offset 0 --length 4096
    shelli fs checksum SESSION /etc/os-release
    shelli fs download SESSION /etc/os-release ./os-release
    shelli fs patch SESSION /etc/motd --from motd.diff --expect-version VERSION
    shelli mount SESSION /remote/dir /local/mnt --expect-instance ID --expect-generation N --expect-context TOKEN

The MCP tools `fs_stat`, `fs_read`, `fs_download` and `fs_write` call those same session operations. They require the same context pins, and `fs_write` uses the same grant and create-or-replace rules as `shelli fs write`.

These require a bound guarded session. They work through the current
authorized user, sudo or Docker context, not a separate SFTP identity.
The capability probe exercises the needed GNU option forms; incompatible
remote tools fail rather than silently choosing another backend. Use
Linux and Bash with GNU coreutils and findutils. No automatic installation.
The private protocol itself also requires its existing tools.

## Request and response

Paths are literal canonical absolute paths, at most 512 bytes, with no
NUL, dot/dot-dot components, trailing slash (except root), or repeated
slash. No globbing, tilde expansion or local resolution. Shelli preserves
byte filenames through base64 in the RPC and JSON fields path_base64,
name_base64 and content_base64. On Unix, pass the desired literal
filename as a CLI argument. JSON is the default for reads; use --raw
only to emit exact file bytes, preferably redirected to a file.
Stat and listing human output escapes filename control characters.
Metadata includes type, permission mode (numeric), size, UID/GID, device,
inode, mtime and ctime at GNU stat's available precision, and an opaque
metadata version bound to the instance, generation, path and stat fields.

Stat is lstat-like: it reports the final symlink or special file without
reading its contents. Traversal through symlink ancestors is refused.
Read/checksum require a regular file; ls requires a real directory.
Lexical /proc, /sys, /dev and common pseudo-filesystem types are excluded
from content access. These shell-level checks are best effort: path
replacement and ancestor races remain possible, and filesystem type
recognition is not exhaustive. They are **not a containment or
authorization boundary**. Existing OS permissions apply. A file
permission error may be reported as NOT_FOUND_OR_DENIED or READ_FAILED.

Per-operation limits:

- Private envelope: 64 KiB, including metadata.
- Content range: 60 KiB decoded, offset 0–1 MiB, EOF explicit.
- Regular file size for read/checksum/download: 1 MiB.
- Directory: nonrecursive, maximum 1000 entries and the private
  envelope limit. Oversized listings fail; no partial listing/pagination.
- Deadline: 1–30 seconds per operation, also subject to daemon policy.
- The existing 3500-byte physical command frame cap can reject unusually
  long or heavily escaped paths before dispatch.

All file content comes from a bounded GNU dd read using nofollow and
nonblock options, or its SHA-256, and directory names from NUL-delimited
GNU find output. Metadata is checked before/after reading or listing.
The existing machine envelope independently checks canonical base64,
length, digest and exact context return. File/version conflicts and
verified producer errors do not automatically poison a healthy context.
An ambiguous private exchange quarantines the session and keeps private
output suppression latched. No filesystem paths/content enter normal
Shelli history or audit payloads; external SSH/Teleport/session recording
and process memory may still contain them.

## Context and version pinning

All commands support --expect-host, --expect-user and --expect-context.
Use --expect-instance together with --expect-generation to reject a
recreated or transitioned context even if it has the same name/identity.
Use --expect-version with a previous stat result to require unchanged
metadata. Instance/generation checks occur under the same daemon lock
as the private lease; version validation happens before payload delivery,
not as an OS-level read lock. Each operation verifies the exact guarded
context independently. A metadata version is not a snapshot or content
digest and is not a future write authorization token.

Downloads stat first, then pin the instance, generation and version for
every range and final full-file checksum. They have a nominal 120-second
overall budget, subject to socket overhead. The CLI stages a private
0600 file in the destination directory, verifies the complete SHA-256,
syncs the staged file, and publishes using an atomic same-directory hard
link with no overwrite. A destination filesystem must support hard links.
No source metadata is preserved except file content. No partial destination
is published on a failed verification. Local parent directory trust is
the caller's responsibility; crash-durable directory publication and
cleanup of a temp file after SIGKILL are not guaranteed. There is no
remote snapshot, multi-round exclusive lease, retry, or filesystem write.

## Validation

The cumulative suite extends Go tests and the existing local/Teleport
managed-task and privileged sudo/Docker transition fixtures. Tests cover
byte filenames, binary range reads, EOF, empty files, symlink and FIFO
rejection, large files, permission errors where non-root, stale version
and generation, verified downloads, no-overwrite publication and unchanged
ordinary history. All remote fixtures are disposable temporary directories
created using existing guarded exec and cleaned only in their original
verified context. Full regression validation pending. Standalone OpenSSH
transport and hostile directory race tests are not covered by the current
integration fixture. No remote write API is implemented.

### Ubuntu Rust coreutils compatibility

Ubuntu 25.10 and later can use Rust coreutils by default. Its dd may
reject non-UTF-8 filename arguments even when ordinary ASCII reads work.
The inline filesystem backend prefers /usr/bin/gnudd and /usr/bin/gnustat
when installed (provided by Ubuntu's gnu-coreutils package), otherwise
uses the normal command names. Capabilities, read and checksum require
a GNU dd version and retain nofollow/nonblock flags; a missing compatible
provider fails UNSUPPORTED. No PATH change, package install, provider
switch or unsafe shell-redirection fallback is performed. The byte-name
regression remains mandatory. The selected backend is still inline-gnu.

Phase 6 full regression passed at 4c2d954 on 2026-12-09 (17 suites, 113.6s).
See [Phase 7A](FILESYSTEM-WRITES.md) for the private outbound diagnostic
and ephemeral write grants. No actual remote mutation API yet.

Phase 7B adds an explicitly authorized, separate bounded write API. See
[Filesystem writes](FILESYSTEM-WRITES.md#phase-7b--staged-write-mvp-validation-pending).
Read-only API behavior and limits are unchanged. Phase 7B validation pending.

## T3A experimental armored read-only backend

Use `shelli fs read SESSION PATH --backend armored-pty-v2 --json` (also capabilities, stat, ls, checksum and download). Without the flag, inline-gnu remains the default. The explicit backend uses the same validated GNU producers and metadata versions, delivered in a digest-pinned armored request. No client code is accepted. No automatic fallback; transport uncertainty stops the local launcher and quarantines the session. Read limits and path-race limitations are unchanged, and writes remain inline with explicit grants. See RAW-MACHINE-TRANSPORT.md. Validation pending.

T3B adds `--backend armored-pty-v2` to `fs write` with the existing exact context pins and write grant requirements; inline remains default. Limits and metadata restrictions are unchanged. See FILESYSTEM-WRITES.md and RAW-MACHINE-TRANSPORT.md. Validation pending.

T4B2 uses one persistent armored download RPC after the initial stat when `fs download --backend armored-pty-v2` is selected. Same 1 MiB cap, 60 KiB read ranges, version and final checksum checks, no local overwrite. Known conflict returns no partial data; uncertain transport is fail-stop, not automatic fallback. Inline remains default.

Armored download and upload now send one chunk per socket message and wait for acknowledgement before the next chunk. The final message is a receipt with no file bytes. The 1 MiB ceiling is unchanged.

## Bulk channel

`shelli bulk download` and `shelli bulk upload` copy a large file with `scp` or `tsh scp` as the normal login. They do not use a guarded session, so a sudo shell or a container on that session does not change the file owner. The file is published only after the checksum matches. There is no separate size ceiling. See [0008-separate-bulk-channel.md](adr/0008-separate-bulk-channel.md).
