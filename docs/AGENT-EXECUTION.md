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
