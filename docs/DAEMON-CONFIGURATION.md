# Daemon configuration and diagnostics (Phase 5D)

The normal background and foreground daemon use a private, optional JSON
configuration. On Linux the default is
`${XDG_CONFIG_HOME:-$HOME/.config}/shelli/daemon.json`. Set
`SHELLI_DAEMON_CONFIG` to select an alternative file. An explicitly selected
missing file fails; an absent default file uses the existing defaults.
A config file must belong to the effective UID, be a regular single-link
0600 file, and have trusted ancestor directories. Unknown and duplicate
fields, trailing JSON and files exceeding 64 KiB are rejected.

Example (all settings optional):

```json
{
  "backend": "file",
  "max_output_bytes": 10485760,
  "stopped_ttl": "24h"
}
```

The default backend is file storage under the daemon's private runtime
directory, with no stopped-record TTL. The optional data_dir and log_file
settings must be absolute paths; the log parent must already exist.
Backend memory loses session history at daemon restart, and max_output_bytes
(default 10 MiB, range 1 byte–1 GiB) applies only to memory storage. This
is not a file retention or archive quota. stopped_ttl is a whole-second
Go duration from 0s to 8760h (365 days); zero disables expiration.
A configured stopped TTL deletes eligible stopped records using the existing
cleanup schedule. Archives and task metadata retain their existing policies.
Choose separate private paths for logs, configuration and data.

The daemon snapshots resolved settings at startup. Explicit foreground
daemon flags override the corresponding file settings. Automatic startup,
daemon start and daemon restart use the file/default settings, not the
flags of an earlier foreground daemon. Editing the config does not change
a running daemon. The separate legacy daemon --mcp mode is unchanged.

## Inspect without starting or restarting

    shelli version --json
    shelli daemon config --json
    shelli daemon status --json
    shelli daemon doctor --json

version reports the CLI build identity, using VCS metadata when embedded
release values are absent. Status reports the running daemon's identity,
startup settings, uptime, active operations/tasks, quarantined sessions,
pending launcher cleanup and audit failure indicator. Doctor compares the
running daemon binary SHA-256 and effective settings with the local client
and desired settings. On Linux the running executable inode is hashed via
/proc/self/exe, even if the executable pathname was subsequently replaced.
On other systems executable hashing uses the executable path and is best
effort. A missing digest or older daemon metadata means unknown, not a
match. Binary equality is not a security attestation or a full protocol
compatibility guarantee. Doctor is advisory; warnings do not alone set a
nonzero exit status. It never dumps terminal output, task data, environment
variables or credentials and does not connect to remote hosts.

## Apply changes deliberately

    shelli daemon doctor
    shelli daemon restart --apply-config

Restart validates the desired schema and performs non-mutating private path
checks before requesting shutdown. If the running daemon reports different
effective settings, --apply-config is required in addition to any --force
needed to disconnect active sessions. A malformed configuration or unsafe
known startup path blocks restart even with those flags. Old daemons may
not report their original settings, so inspect old startup arguments and
storage paths before upgrading. There is no automatic restart, live reload
or command replay. A valid preflight is not a guarantee of startup success
(e.g. disk failures, changed permissions/configuration, occupied sockets);
configuration is read again on launch. Changing storage backend or data
directory is not a data migration.

## Validation

The isolated regression runner writes a private empty configuration for
each suite, independent of the operator's real config. The daemon lifecycle
suite exercises diagnostic non-mutation, same-binary reporting, config
drift, restart refusal, explicit apply and configured automatic startup.
Go tests cover strict parsing, permissions, default handling and bounds.
Full Phase 5D validation is pending.

Phase 5E adds file_history_bytes (default 64 MiB per session),
archive_max_bytes (default 1 GiB) and archive_max_count (default 128).
See [history retention](HISTORY-RETENTION.md) for destructive eviction,
startup compaction, archive admission and safe display semantics.

Phase 5F adds optional daemon-wide policy ceilings and bounded audit
rotation, with opt-in required admission audit. See [operation policy](OPERATION-POLICY.md).
