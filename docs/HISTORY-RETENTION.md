# Terminal display and history retention (Phase 5E)

## Safe display

Ordinary CLI read, exec and search text output now escapes control characters
using the same printable-UTF-8 renderer as task streaming. Ordinary text
normalizes CRLF to LF; standalone CR, ESC, BEL, C1 controls, Unicode format
controls and invalid UTF-8 are escaped rather than emitted as terminal
instructions. OSC/DCS/CSI payload text may remain visible, but control bytes
are inert. This is not terminal emulation, a secret redactor or a defense
against semantic prompt injection.

Use --raw on read, exec or search to opt out of safe display, preferably
redirecting to a file rather than a terminal. Raw and --strip-ansi or --json
are mutually exclusive. --strip-ansi remains available for compatibility
and is followed by safe rendering in text mode. JSON output retains the
existing string representation; JSON decoding and reprinting must still
be handled safely by the consumer. Raw text RPCs remain UTF-8 string
based, not an exact arbitrary-binary API; private machine payloads are the
binary-safe path. Task streaming still supports its own incremental safe
renderer and raw option. Read-follow escapes each returned chunk; split
UTF-8 or CRLF may be rendered differently across polls. No claim is made
that every legacy TUI/emulator, MCP client, diagnostic or third-party
consumer is hardened by these CLI changes.

## File history retention

New daemon.json settings (with defaults):

    {
      "file_history_bytes": 67108864,
      "archive_max_bytes": 1073741824,
      "archive_max_count": 128
    }

File history is capped per session (4 KiB–1 GiB in config; default 64 MiB).
On overflow, the newest 75% of the configured cap is retained to amortize
compaction. Memory history continues to use max_output_bytes. Raw retained
history bytes are not sanitized or transformed on disk. Existing file
histories above the configured limit are compacted at startup, including
stopped sessions: **back up large transcripts before upgrading if needed**.
Compaction drops old bytes permanently; it does not create an archive.
A temporary staged file may require additional disk space during compaction.

A private staged replacement and durable transaction journal preserve
the exact adjusted metadata across interrupted compaction. Startup
recovery consumes a committed journal idempotently, or discards a stage
that was never journaled. A live compaction failure blocks subsequent
storage operations for the affected session until restart/recovery.
The daemon continues independent framed captures; storage append failure
sets history_failed on managed status and increments the diagnostic
history_failed_sessions count for the current daemon lifetime.

read --all --json returns cumulative dropped_bytes; read --cursor NAME
--json returns unread evicted bytes for that cursor since its last read.
Positions remain relative to retained history. info --json adds
output_dropped. Legacy blocking reads and legacy exec detect changed
eviction counters and fail rather than using a shifted history offset.
They are not transactional command execution; use guarded framed exec
and task APIs for reliable completion. Named cursors and history readers
are still not instance-pinned. Read-follow remains a polling observer.

## Archive budget

Archive admission is limited by total logical file bytes and directory
count (default 1 GiB and 128 archives). Config bounds are 4 KiB–1 TiB and
1–10000 directories. Metadata bytes and interrupted archive staging
directories count against the budget. Existing archives are never
automatically deleted; replacement fails before launching a new session
if another archive would exceed the budget. Review existing archives and
remove or move them explicitly, or deliberately change the configured
budget. Limits are not a global daemon disk quota: session count, audit
logs, task records, temporary files and filesystem allocation overhead
are separate. There is no automatic archive TTL in this phase.

## Validation

Go regressions cover bounded retention across restart, independent cursor
loss accounting, interrupted compaction before journal/after journal/
after output rename/after metadata commit, and non-destructive archive
admission. The cumulative lifecycle script checks safe versus raw CLI
output without printing active controls to a terminal, file retention,
loss reporting and configuration. Full validation pending.
