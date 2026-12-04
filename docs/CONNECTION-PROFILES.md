# Reusable guarded connection profiles (Phase 5C)

Profiles are local, declarative connection definitions. They do not store
credentials or authorize privilege changes. No new parser dependencies are
required: the first version uses JSON rather than YAML.

## Configuration

Default: `$XDG_CONFIG_HOME/shelli/profiles.json` (normally
`~/.config/shelli/profiles.json` on Linux). Override with
`SHELLI_PROFILES_FILE` or the global `--profiles-file PATH` flag, which
takes precedence. Create the file as the daemon's OS user:

    install -d -m 700 "${XDG_CONFIG_HOME:-$HOME/.config}/shelli"
    (umask 077; touch "${XDG_CONFIG_HOME:-$HOME/.config}/shelli/profiles.json")
    chmod 600 "${XDG_CONFIG_HOME:-$HOME/.config}/shelli/profiles.json"

Populate the file with a JSON object like:

```json
{
  "profiles": {
    "craftytools-dev": {
      "transport": "teleport",
      "target": "cp-craftytools-dev",
      "expected_host": "cp-craftytools-dev.core.craftypenguins.ca",
      "expected_user": "cp-chris",
      "guarded": true,
      "ready_timeout": 120,
      "execution_timeout": 300,
      "privilege": {
        "ttl": "30m",
        "idle_timeout": "10m"
      }
    }
  }
}
```

The config must be an owned, regular, single-link 0600 file, with trusted
ancestor directories; symlinks, unknown fields, duplicate JSON keys and
trailing documents are rejected. Size limit 256 KiB, max 128 profiles.
The entire file is validated before a profile is used. Inspecting profiles
does not start the daemon or connect to remote hosts.

Supported transports:

- local: omit target; explicit hostname and effective username required.
- ssh: target is an SSH hostname/alias or user@hostname; uses BatchMode=yes,
  StrictHostKeyChecking=yes, and a forced PTY. Set up host trust and keys in
  the usual OpenSSH configuration. SSH config may still supply its own
  proxy/jump configuration.
- teleport: target is a node name or user@node; uses tsh ssh with
  --no-relogin, --request-mode=off and -tt. Authenticate separately with tsh
  login. Existing authorization and recording policies still apply.

Targets are conservative single tokens, not shell commands. Use SSH aliases
for ports and more complex connection settings. IPv6 literal targets,
arbitrary launch commands, environment settings, passwords and secrets in
the profile schema are intentionally unsupported. All profiles are guarded;
guarded may be omitted or true, never false.

## Usage

    shelli profile list
    shelli profile show craftytools-dev --json
    shelli create dev-user --profile craftytools-dev
    shelli context dev-user --wait-ready --bind --timeout 90 --json
    shelli create dev-logs --profile craftytools-dev
    shelli context dev-logs --wait-ready --bind
    shelli exec dev-logs --shell --detach 'journalctl -f'

Profiles cannot be combined with --cmd, --expect-host, --expect-user,
--ready-timeout, --env, --cwd, --tui or --if-not-exists. Terminal dimensions
and the existing guarded replacement flags are allowed. Use a different
profile for differing connection settings. Explicit --guarded is allowed
but not necessary. Profile selection never automatically binds or elevates.

On creation the daemon independently validates the profile and generates
the launcher. A new session stores a resolved snapshot of its profile
metadata and defaults, visible in context --json, list/info managed
metadata and archived stopped metadata. Later edits or removal of the
local profile file do not change that session.

## Defaults and overrides

- ready_timeout: default 120 seconds; 1–900.
- execution_timeout: default 300 seconds; 1–3600. Applies to framed
  exec --shell, including detached and interactive tasks, when no explicit
  --timeout is supplied. Explicit --timeout remains available (including
  the existing 24h detached limit). The default is resolved by the daemon
  under the operation lock, not via a separate status request.
- privilege.ttl: default 30m; whole seconds from 1s to 24h.
- privilege.idle_timeout: default 10m; whole seconds from 1s to 24h.
  Used on explicit sudo/Docker entry unless the corresponding enter
  --ttl or --idle-timeout is supplied. These are defaults, not immutable
  maximum policy ceilings. Entering a child does not extend ancestor
  authorization. No automatic privilege grant.

Legacy non-profile sessions keep their existing defaults. Readiness
observer, transition, machine probe and legacy exec timeouts are unchanged.
New daemon actions are used for profile creation and implicit framed
execution deadlines; rebuild and restart an old daemon before using the
updated CLI. Never force restart active sessions just to load a profile.

## Replacement

    shelli context dev-user --json
    shelli stop dev-user --expect-instance OLD_INSTANCE
    # Wait for stopped and launcher_cleanup_pending absent/false.
    shelli create dev-user --profile craftytools-dev --replace-stopped --expect-instance OLD_INSTANCE
    shelli context dev-user --wait-ready --bind

The replacement reads the current profile definition, archives the old
retained transcript/metadata and gets a new instance. Old tasks and
context tokens are not adopted.

## Validation

The cumulative suite retains direct creation and covers profile config
privacy, schema/target rejection, two independent local profile sessions,
default/explicit execution deadlines, profile replacement over local and
Teleport connections, and actual sudo/Docker transition defaults and
explicit overrides. Ordinary OpenSSH launcher construction is unit-tested;
a real OpenSSH endpoint is not included in the Teleport test fixture.
Full Phase 5C validation pending.
