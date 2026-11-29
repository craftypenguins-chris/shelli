# Deterministic Bash execution (experimental)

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
