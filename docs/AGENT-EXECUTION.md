# Deterministic Bash execution (experimental)

Project-wide sequencing and status: [Master development roadmap](DEVELOPMENT-ROADMAP.md).

Create an idle Bash session using existing OpenSSH authentication:

    shelli create target --cmd "ssh -tt target bash --noprofile --norc -i"
    shelli exec target --shell "cd /etc"
    shelli exec target --shell "pwd"
    shelli exec target --shell "false"
    echo $?

The final status should be 1. Use --json for output, exit_code and completed.
The default framed timeout is 300 seconds; override with --timeout.
Use a fresh, idle Bash session. Do not use this mode for REPLs or TUIs.
Commands run in the same Bash process, not a subshell. Bash eval is used
inside a conditional, so errexit semantics differ from ordinary execution.
Avoid exit, exec, interactive prompts, background jobs, terminal mode changes
and shell hooks that interfere with framing. Output is buffered and stdout
and stderr are merged by the PTY. Commands must fit the supported PTY line
length. Buffer truncation may cause an uncertain outcome. On timeout or
disconnect, do not retry automatically: inspect the target and recreate the
session. A timeout does not guarantee cancellation. Raw input is blocked
while a framed command runs. Do not clear, kill or replace an active session.
This is an initial implementation, not production validated.

## Guarded execution (experimental)

Inspect the current shell before issuing commands:

    shelli context target --json
    token=$(shelli context target) || exit 1
    shelli exec target --shell --expect-context "$token" 'hostname; id; pwd'

Review the hostname and user before trusting a token. Keep the verified token;
do not recapture it automatically before each command. The token binds the
hostname, effective username/UID, Bash PID, boot ID, PID and mount namespaces.
It normally changes on entering or leaving sudo or a container, reconnecting
or recreating the shell. It does not track cwd changes.

You can also require exact hostname and username (case sensitive under standard
Bash settings), using the output of hostname and id -un:

    shelli exec target --shell --expect-host myhost --expect-user cp-chris 'id'

All supplied expectations must match. Checks execute in the same framed
command before the requested input, with no intervening Shelli send.
A rejected guard returns status 125 and --json reports guard_rejected=true.
A remote command itself may return 125; JSON distinguishes the cases.
A rejected guard is completed but the requested command was NOT executed.
Transport failure is not evidence of rejection or remote completion.

These are accidental-context protections, not an authorization or isolation
boundary. They assume a trusted idle Bash, standard shell configuration,
Linux /proc, and trustworthy remote hostname/id/cat/readlink commands.
Raw send, legacy exec, commands that change context internally, and unguarded
--shell remain possible. Keep human approval for sudo and destructive actions.
For shell transitions, use raw send only after confirming current identity,
wait for the prompt and any MFA, inspect the new context, then pin its token.
Do not automatically retry timeouts or context mismatches.
Restart the daemon after updating (stopping the daemon closes active sessions).

## Automated CLI integration tests

Build only after unit tests pass:

    go test ./... && go build -o shelli .

The integration suite uses a disposable session and removes it on exit.
It does not stop the daemon or touch existing named sessions. Ensure any
running daemon is from the same build before testing.

Run local Bash/PTY tests without network access or privilege escalation:

    bash tests/agent-execution.sh

Run on an explicitly approved Teleport development target (example):

    bash tests/agent-execution.sh --teleport dev-server \
      --expect-host dev-server.example.com --expect-user developer \
      --sudo --container app

Omit --sudo and --container unless those transitions are authorized.
Approve MFA manually if prompted. The script waits for a clean Bash prompt
(up to 90 seconds), then checks identity; it never supplies MFA responses.
The target and container require Bash and standard Linux identity tools.
Tests use read-only commands and temporary shell variables/functions;
sudo and Docker entry are real, authorized interactive shell transitions.
The local suite also tests timeout quarantine. A failure stops the suite,
prints the last sanitized terminal lines and removes its temporary session.
The script does not replace existing sessions, stop containers or change
remote configuration. If a daemon from an older build is active, shut it
down separately after coordinating with any other session users.

## Daemon lifecycle

    shelli daemon status
    shelli daemon status --json
    shelli daemon start
    shelli daemon stop
    shelli daemon restart

Status and stop do not start a stopped daemon. Stop and restart refuse
to disconnect running sessions unless explicitly given --force. Shutdown
preserves file-backed session history but ends live connections; memory
backed history is lost. Restart starts the current executable with default
background settings, not custom foreground daemon arguments.

For upgrading from an older Shelli daemon on Linux with pidfd support:

    shelli daemon restart --force

Legacy shutdown requires --force because the older server cannot enforce
the atomic active-session check. Linux identifies the old daemon through
its Unix socket peer and sends SIGTERM via pidfd. On other platforms or
kernels without pidfd support, manually stop the old daemon once.
The original foreground command (shelli daemon) and --mcp remain available.
