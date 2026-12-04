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

## Managed contexts (Phase 3A/3B, experimental)

Create an explicitly guarded, initially unbound session. The @SHELLI_BASH@
placeholder is expanded by the daemon into a clean Bash launcher with a
unique readiness prompt. A local session can omit --cmd.

    shelli create dev-user --guarded --expect-host dev-server.example.com \
      --expect-user developer --cmd 'tsh ssh -tt dev-server @SHELLI_BASH@'
    shelli read dev-user --all --strip-ansi
    shelli context dev-user --bind --json
    shelli exec dev-user --shell 'hostname; whoami; pwd'
    shelli context dev-user --json

Complete authentication before binding. If the exact nonce prompt has not
appeared at the end of the captured stream, bind fails without sending input;
retry only the not-ready error after authentication. Once ready, bind runs a
framed host/user-guarded identity probe, then pins the token under the same
session lease. An actual mismatch or uncertain completion quarantines the
session. Recreate it rather than rebinding automatically. Explicit command
expectations can narrow but cannot override the pinned context. Plain context
inspection reports the last verified identity, not a new remote probe.
The JSON includes instance ID, generation and readiness state; list --json
also exposes managed status. Stopped history retains initial identity metadata,
not a reusable live token.

Managed sessions currently forbid raw send, legacy exec, clear and resize
while running; stop/kill refuse during a managed command. Force daemon
shutdown still ends all sessions. Unmanaged sessions remain available.
MFA approval is external/human; interactive password/OTP forwarding is not
implemented. Managed enter/leave and explicit recovery are described below.
Only launchers that preserve the generated PS1 and start interactive Linux
Bash are supported. The nonce is a readiness aid, not cryptographic proof
against a malicious remote endpoint. Guarded shell execution still assumes
trusted idle Bash and standard remote tools.

Regression tests (local and two independent approved Teleport sessions):

    bash tests/managed-context.sh
    bash tests/managed-context.sh --teleport dev-server \
      --expect-host dev-server.example.com --expect-user developer

Use an updated daemon. Tests create unique disposable sessions, use shell
variables and read-only commands, and do not modify remote files.

## Managed context transitions (Phase 3D, experimental)

On a bound guarded session:

    shelli enter dev-user --sudo --fresh-auth
    shelli exec dev-user --shell 'id -u'
    shelli enter dev-user --docker cp-tools
    shelli context dev-user --tree
    shelli context dev-user --json
    shelli leave dev-user
    shelli leave dev-user

Explicitly authorize each privilege or container transition. --fresh-auth
passes sudo -k with the command to disregard cached authentication; actual
MFA depends on remote sudo/PAM policy. Shelli does not assert that Duo ran.
Approve a push externally if prompted. No automatic password/OTP input,
generic raw input, or interactive challenge selection is supported yet.
Use another local terminal for context --json and read --strip-ansi while
enter is waiting. authentication_pending means sudo entry is in progress,
not proof of an actual MFA prompt. Default entry timeout is 120s.

A same-identity nested Bash can be entered with --shell, useful for local
tests without elevation. Arbitrary --cmd transitions are deferred until
destination verification is defined. Docker resolves the selected container
to its full immutable ID and independently probes the default exec identity;
the new Bash must match host, UID, boot and PID/mount namespaces and differ
from the parent environment. A container sharing both namespaces is rejected.
Sudo must return root UID 0 in the same host/boot/PID/mount namespace; unusual
PAM namespace setups fail closed. Docker and sudo launchers must preserve PS1.

The daemon holds one exclusive lease through verification and transition.
Each child has its own unique prompt and saved parent launch frame. Leave
requires the expected child, completion of its original parent launch, and
an exact verified parent token. It never exits the initial context. Generation
increments on each successful enter/leave. A known child exit is rejected
before writing the next command. Unknown or mismatched identity quarantines
the session without automatically repinning; stop/kill and recreate after
inspection. If sudo is denied and the original parent is positively verified,
the entry reports failure and retains the parent. Timeout is not guaranteed
remote termination: inspect and explicitly close the disposable session.
Ordinary managed commands also wait briefly for the expected Bash prompt;
changing PS1 or terminal behavior may require recreation.

Run these after rebuilding and restarting the daemon:

    bash tests/managed-transitions.sh
    bash tests/managed-transitions.sh --teleport dev-server \
      --expect-host dev-server.example.com --expect-user developer \
      --sudo --fresh-auth --container app

Tests create disposable shells and never stop a Docker container or alter
remote files. Record whether Duo was actually observed; success alone does
not prove MFA. Test denial separately on an authorized disposable session.
Privilege expiry and restricted explicit recovery are described below. Scoped
interactive authentication input and full MCP parity remain future work.

## Managed authorization, recovery and audit (Phase 3E/3F)

    shelli list --details
    shelli context dev-user --json
    shelli enter dev-user --sudo --fresh-auth --ttl 30m --idle-timeout 10m
    shelli enter dev-user --docker cp-tools --ttl 15m --idle-timeout 5m

Sudo and Docker entry default to 30 minutes maximum lifetime and 10 minutes
idle. Overrides are positive whole-second durations up to 24 hours.
Nested Bash cannot override ancestor limits. The lifetime begins when the
child is verified; successful operations refresh idle activity, not lifetime.
Busy time is not idle time. Inspecting status or output does not renew
authorization. Initial context (even if root) and ordinary nested Bash
without an elevated ancestor do not have these limits.

Expiry denies admission of new execution/entry, not cancellation of an
already admitted command, revocation of remote OS authority or guaranteed
termination. The daemon deliberately retains the expired context; it does
not silently switch to the parent. Explicit verified leave remains allowed,
including through descendants of expired contexts. Stop/kill is an alternative
when idle. Time limits are operational guardrails under the private same-UID
trust model, not a security sandbox.

The daemon observes child launch completion markers as output arrives.
Idle unexpected child exit sets uncertain_reason=child_exited even before
the next command; execution rejects with 125. Inspect the saved stack, review
the intended ancestor token, then explicitly recover:

    shelli context dev-user --tree
    shelli context dev-user --json
    shelli context dev-user --recover --expect-context '<saved-parent-token>' --json

Recovery requires observed completion of every skipped child, exact saved
prompt, and a fresh guarded identity probe of the selected ancestor. It
increments generation and never renews expired privilege. It cannot recover
arbitrary context mismatches, authentication timeouts or uncertain command
completion. Recreate those sessions. No automatic repinning.

The private security-audit.jsonl file under the runtime directory records
daemon lifecycle, session creation, context binding, managed execution
outcomes, raw-input denials, privilege expiry, context loss and transitions/
recovery. Commands, output, authentication responses and tokens are omitted.
The log is mode 0600. Startup refuses an unsafe log; write failure is exposed
as audit_failed in daemon status --json (logging is best effort, not a
fail-closed audit service). Same-UID logs are not tamper-proof; rotation,
comprehensive denial/lifecycle audit coverage and separate broker identities
remain future work.

The existing managed-transitions suite now also checks idle loss/recovery
locally and real lifetime/idle expiry of disposable Docker exec shells when
--container is supplied. Go tests include simulated sudo rejection and
timeout using a fake executable scoped to a disposable local shell; they do
not assert a real Duo denial. Real denial and timeout still need approved
manual validation. No new remote file or service modifications are required.

## Incremental execution capture and atomic cursors (Phase 4A, experimental)

The PTY reader now feeds an incremental nonce-frame parser before appending
terminal history. Ordinary framed commands, context probes and transitions
no longer repeatedly read the full transcript. The parser handles split
markers, ignores unrelated nonces and malformed markers, and records completion
even if a memory-backed transcript has evicted the beginning of the frame.
Managed prompt readiness uses a bounded suffix of live PTY output.

A synchronous exec result retains the first 8 MiB of command output, with
output_truncated and dropped_bytes fields in JSON if more was produced.
Plain output warns on stderr. A successful exit code remains the remote exit
code even when output was truncated. Machine transition probes use a stricter
64 KiB cap and refuse truncated identity results. Terminal history still
contains the existing raw PTY stream (including framing and echo); this is
not the private filesystem payload channel.

Terminal cursor reads are now atomic per storage backend, including concurrent
reads of the same cursor. Distinct cursors consume independently. On memory
history eviction, read --json exposes dropped_bytes for incremental reads,
and plain reads/follow warn on stderr. The position field remains relative
to retained history for compatibility. Full history reads are not lossless
on the memory backend. Older client methods and legacy blocking wait/settle
paths do not expose all eviction metadata. TUI snapshot semantics are unchanged.

    shelli read dev-user --follow --cursor observer-a
    shelli read dev-user --follow --cursor observer-b

Following only observes session output; it does not own, cancel or detach
a command. The existing follow path still polls the daemon. Avoid printing
untrusted raw terminal escapes; full streaming-safe OSC/DCS filtering remains
planned. No detached-task or task cancellation commands are shipped yet.

Run go test ./... and the existing local/Teleport managed-transition and
managed-context suites after rebuilding and restarting the daemon. New Go
tests cover every split position of a frame, malformed markers, output cap,
tiny history eviction, concurrent same-cursor consumption, and memory loss
accounting.

## Daemon-owned tasks (Phase 4B, experimental)

Start a detached command only in a bound guarded session:

    id=$(shelli exec dev-user --shell --detach 'make build')
    shelli task list --session dev-user
    shelli task status "$id" --json
    shelli task output "$id"
    shelli task wait "$id"

--detach returns a task ID after the daemon reserves the same per-session
lease used by synchronous execution and durably records acceptance.
With --json it returns a starting status, not evidence of command success.
The worker owns the command independently of the initiating client.
Other sessions may execute concurrently; exec, enter/leave, raw input,
clear, stop and kill cannot take over the reserved guarded session.
Same-frame context verification and privilege limits remain enforced.
Default timeout is 300 seconds; detached/follow tasks support up to 86400 seconds (24h). Synchronous exec remains limited to 3600.

States: starting, running, completed (including nonzero remote exit),
rejected (guard/admission failure), unknown (execution attempted but
completion unverified). Wait propagates a known remote exit code; unknown
or rejection without a verified code returns an error. An observer
timeout (--timeout SECONDS on task wait) or Ctrl+C ends the observer only,
not the task. A task execution timeout quarantines the session; it is
not proof that the remote process terminated.

task output reads a finite snapshot, including partial output while running.
Each observer starts from its own --offset (bytes); reads do not consume
another observer's data. --json returns a single page (up to 256 KiB),
base64 data and next_offset. Plain output preserves printable UTF-8 and escapes control and invalid bytes except newline/tab. --raw is an explicit unsafe-terminal opt-in intended for trusted output or redirection. Live --follow is available; cancellation and task input remain planned.

Task output retains the latest 8 MiB per task in a rolling in-memory buffer, with explicit dropped_bytes and absolute offsets. At most 32 records are retained, including active tasks;
terminal records expire after one hour or are evicted oldest-first to
make space. Never evict active tasks. Full task capacity rejects new
requests. Terminal transcript remains separate and may retain more output.

Private task metadata lives in runtime/tasks/<task-id>.json (0600).
Acceptance is persisted before command dispatch, and terminal status is
atomically replaced on completion. Commands, tokens and captured output
are excluded from these records. Active records recovered after restart
become unknown, never replayed. Completed exit status is retained, but
output_available=false after restart (task-specific output is volatile).
Persistence failures during completion are explicitly reported in memory;
a restart may then only recover the older accepted/unknown record.
Daemon status --json includes active_tasks and context --json active_task.
Task audit events include task_id. Task metadata persists even with the
memory transcript backend.

Validation:
    go test ./...
    go build -o shelli .
    bash tests/managed-tasks.sh
    bash tests/managed-tasks.sh --teleport dev-server \
      --expect-host dev-server.example.com --expect-user developer

Both scripts isolate the local daemon via TMPDIR and only operate on
disposable sessions. They test observer timeout, session collision,
parallel tasks, state preservation, nonzero exit code, restart uncertainty
and retained terminal metadata. They do not escalate or edit remote files.

## Task streaming (Phase 4C, experimental)

    id=$(shelli exec dev-user --shell --detach --timeout 86400 'journalctl -f')
    shelli task output "$id" --follow
    shelli task output "$id" --follow --offset 1048576
    shelli exec dev-user --shell --follow 'make build'

Combined exec --follow starts a guarded task, prints the task ID to stderr,
streams output to stdout, and propagates its known remote exit code on
completion. Ctrl+C/SIGTERM detach the observer only (nonzero CLI exit);
the task remains daemon-owned. task output --follow reports observation
success independently of the task's exit code; use task wait for that code.
A follower drains the final available bytes before returning. The polling
interval defaults to 100ms and can be changed with --poll-ms (50–5000).
Polling uses independent, bounded 256 KiB pages. No observer pins the
buffer; a slow reader or blocked local stdout does not stall PTY capture.

Detached tasks keep the latest 8 MiB, unlike synchronous shell exec which
still retains the first 8 MiB. Task status exposes output_start and
output_end as absolute byte offsets, output_bytes as retained size, and
dropped_bytes as cumulative evicted bytes. task output --json returns one
page with start_offset, next_offset, lost_bytes and base64 data. Requesting
an evicted offset resumes at the earliest retained offset and reports
exactly how many requested bytes were lost; future offsets are rejected.
A finite snapshot is bounded by the output_end observed on the first page.
If data is evicted while reading, it may contain reported gaps. Task output
is still volatile across daemon restart. Retention and maximum task count
are unchanged. Terminal transcript storage remains independent and raw;
file-backed history can grow during long-running monitoring.

Safe display preserves printable UTF-8 (including code points split across
pages), LF and TAB, and visibly escapes other control bytes, malformed UTF-8
and format controls. It does not send raw ESC/OSC/CSI/DCS instructions to the
terminal. This is a conservative literal display, not a terminal emulator:
escape-sequence contents remain visible, CR is escaped, and no redaction
or protection against deceptive text is promised. --raw bypasses display
safety; --json is single-page only and uses base64. On a reported output
gap incomplete UTF-8 is flushed as escaped bytes rather than joined across
missing data. Full safe filtering of legacy read/exec paths remains pending.

Detached/follow execution supports 1–86400 seconds; no unlimited deadline.
Existing authorization expiry semantics are unchanged: expiry blocks new
operations, not work already admitted. Long-running privileged tasks are not
automatically terminated by expiry. Cancellation is Phase 4D. Use a
dedicated session for monitoring and only start tasks you intend to leave
running. An execution timeout still marks an unverified outcome as unknown.

The existing managed-tasks.sh suite now checks two concurrent followers,
observer interrupt without cancellation, combined execution exit status,
24h deadline acceptance and local >8 MiB rolling capture. Unit tests check
ring wrap, offset gaps and safe rendering across arbitrary byte splits.

## Controlled task input and interruption (Phase 4D, experimental)

    shelli task cancel TASK_ID --json
    shelli task wait TASK_ID
    shelli task input TASK_ID --ctrl-c

Cancellation sends one Ctrl+C to the task's PTY, only after the same-frame
context guard has succeeded. It is a request, not proof that a process or
its descendants have terminated. The daemon retains the lease, closes
further control requests, and checks the exact original prompt and context
token before allowing reuse. The verification grace is up to 10 seconds
(and the existing command timeout still applies). If the original frame
completes with a valid remote exit code, status is completed with that code
and cancel_requested=true. If the frame was abandoned but the same shell
is verified, state is interrupted, context_verified=true, with no invented
exit code. task wait reports an error for an interrupted task without a
verified exit code. An ignored interrupt, uncertain write or failed
verification quarantines the session and records unknown. No automatic
replay, SIGKILL escalation or process-tree termination is attempted.
Ctrl+C in an output follower continues to detach that observer only.

Text input is deliberately cooperative, not raw input to arbitrary programs.
Explicitly opt in and use the supplied Bash helper in the task:

    id=$(shelli exec dev-user --shell --detach --interactive 'shelli_read && printf "%s" "$REPLY"')
    shelli task status "$id" --json
    shelli task input "$id" 'example answer' --sequence 1
    shelli task wait "$id"

Wait for input_ready=true, then use the exact input_sequence value shown.
Each request accepts one reply. The helper sets REPLY, with no eval of
the supplied text. It must be called directly in the interactive task
subshell, not from pipelines or command substitution. The interactive task
runs in a subshell, so shell variables, cwd and functions changed by it
do not persist in the parent. The parent enables Bash interactive_comments
for inert late replies. The protocol encodes printable ASCII (0–512 bytes)
in a comment-prefixed, task- and sequence-specific hex line. Newline is
provided automatically. No arbitrary control bytes, passwords or MFA
responses are supported; the terminal transcript may contain input,
and encoding is not encryption. Do not use this for authentication or
untrusted programs that change terminal/shell semantics. A remote command
can exit between observation and delivery; this cooperation protocol is
not a security boundary. The daemon checks the active task, session
instance, generation and pending request, and verifies shell return before
releasing a controlled task. Expired privileges deny new text input;
cancellation remains available for an admitted task.

The normal and remote managed-tasks suite tests both controls; the
privileged managed-transitions suite additionally tests each in sudo and
Docker contexts. The full runner includes these automatically. Go tests
cover stale/invalid input, ignored interrupts and quarantine. Rebuild and
restart the normal daemon only when it is safe; the test runner builds and
uses its own isolated binary.

## Private machine payload protocol (Phase 4E, experimental)

    shelli machine probe dev-user
    shelli machine probe dev-user --size 65536 --json
    shelli machine probe dev-user --size 256 --raw > fixture.bin

The diagnostic command generates a known synthetic binary payload inside
the current bound guarded Linux/Bash context. No arbitrary shell producer,
file path, upload or file-write API is exposed. The default size is 65536
bytes (range 0–65536); the operation deadline defaults to 30 seconds
(range 1–30). The remote environment needs Bash and compatible GNU
head, base64, wc and sha256sum. The daemon verifies same-frame context,
holds the exclusive lease across the exchange and a second context
probe, and returns the original instance ID and generation. No task
record is created. Busy, expired, unbound and uncertain contexts reject
operations. Up to 16 private operations may run across different sessions.

The wire format is the existing nonce-bound begin/end frame with an
inner RS + nonce + :P:decimal_length:sha256 + US header, canonical base64
body, and RS + nonce + :Q + US trailer. The frame parser handles arbitrary
PTY read boundaries, and the decoder accepts only a complete successful
frame, exact length, canonical encoding and matching SHA-256. The CLI
independently verifies digest, count and expected fixture. This is
integrity checking, not cryptographic authentication of an untrusted host.

The daemon intercepts the entire private exchange before terminal storage,
ordinary frame captures and task output. Echo, diagnostics, machine payload
and the post-operation probe are deliberately omitted from local history.
No payload is included in task metadata or security audit records. Bounded
private frame and terminal-tail memory is still used; no secure memory
erasure is promised. On uncertain completion or malformed payload, the
session is quarantined and further PTY history remains suppressed until
session destruction, including late-arriving bytes. A verified nonzero
producer exit returns an error without exposing its diagnostics. Normal
successful operations resume ordinary terminal capture after verified
prompt/context return.

The payload is received through the existing PTY; external SSH/Teleport
recordings and authorized monitoring still apply. This is not encryption,
a confidentiality boundary against the daemon UID, or a way to evade
recording policy. The initial receive-only implementation does not accept
file paths or outbound payload bytes. Multi-round filesystem transactions,
safe upload/write transport, capability negotiation and safe legacy
terminal rendering remain future work.

The default, remote and privileged cumulative suites now verify synthetic
binary payloads, digest, size bounds, context checks and byte-identical
local history before/after private operations. Go regressions additionally
cover every frame split, malformed data, all 256 byte values in the decoder,
busy sessions, nested contexts and timeout with delayed private bytes.

## Session readiness and transport loss (Phase 5A)

Create a guarded session, then wait for its unique prompt and bind it:

    shelli create dev-user --guarded --expect-host HOST --expect-user USER \
      --cmd 'tsh ssh --no-relogin --request-mode=off -tt TARGET @SHELLI_BASH@' \
      --ready-timeout 120
    shelli context dev-user --wait-ready --bind --timeout 90 --json

Run tsh login in your own terminal before connecting when necessary.
No password, OTP, or automatic authentication response is sent by Shelli.
The daemon's initial prompt deadline defaults to 120 seconds, configurable
from 1 to 900 seconds with --ready-timeout. It stops counting when the
exact initial prompt has been observed. If the deadline passes before the
prompt is observed, the session is quarantined; a late prompt cannot reopen
it. Explicit stop/kill and recreate after resolving authentication. The
deadline does not automatically terminate the launcher or revoke credentials.

context --json retains the existing state values and adds readiness,
readiness_hint, ready_deadline (while initial deadline is pending),
stop_reason and launcher_exit_code (only when actually observed).
Readiness values include starting, authentication_pending,
connection_pending, prompt_ready (unbound), verified, prompt_pending,
executing, expired, timed_out, uncertain and closed. Transition states
retain their existing meanings. Auth/connection hints are heuristic
classification of bounded recent startup output, not proof of an MFA
challenge, rejected credentials or server availability; the actual text
is not included in structured readiness metadata or audit events.

context --wait-ready (without --bind) observes prompt readiness; it does
not verify a new context or send commands. Add --bind for a single
instance-pinned identity probe after the exact prompt appears. A name
reused by another session during the wait cannot silently bind the
replacement. A failed bind is never automatically replayed. The observer
timeout defaults to 90 seconds (1–900); it is separate from the daemon
startup deadline. Ctrl+C stops the polling observer; a bind already sent
to the daemon may still finish. Socket RPC timeouts may extend the nominal
observer budget. Existing explicit context --bind remains supported.

PTY closure is published before waiting for the local launcher to exit.
Managed operations refuse further execution on that transport; active
tasks without a verified completion frame remain outcome unknown. The
local launcher exit code, if observed, is separately retained in stopped
metadata, never used as a remote task exit code. A connection that is
silently stalled but has not closed is not necessarily detectable;
operation deadlines still apply. No automatic reconnect, session replay,
or proof of remote process termination is provided. Existing stopped
history remains available.

Validation: synthetic auth delay, launcher failure, startup timeout and
late prompt, instance mismatch and active-task loss in Go tests; pinned
wait-and-bind in local and Teleport integration. Full regression pending.

## Guarded session replacement and launcher cleanup (Phase 5B)

Use context SESSION --json to obtain the current instance_id. Stop with
an explicit instance expectation, then wait until state is stopped and
launcher_cleanup_pending is absent or false. Create a new guarded session
with the desired connection options:

    shelli stop dev-user --expect-instance OLD_INSTANCE
    shelli context dev-user --json
    shelli create dev-user --guarded --replace-stopped --expect-instance OLD_INSTANCE \
      --expect-host HOST --expect-user USER --cmd 'tsh ssh --no-relogin --request-mode=off -tt TARGET @SHELLI_BASH@'
    shelli context dev-user --wait-ready --bind --timeout 90 --json

Replacement refuses running, busy, unmanaged or unreaped sessions. With
--expect-instance, a missing or different instance also fails. Without
that expectation, --replace-stopped can create a previously absent name.
The new session is unbound with a fresh instance, prompt, context stack,
history and cursors; no command, privilege or task is replayed. Old task
records retain their existing instance and expiry rules.

The daemon copies the old retained transcript and metadata into a private
archive directory under its runtime archives directory (0700, files
0600). The archive is published before a replacement launcher starts.
The create response includes archive_path. File-backed transcripts are
streamed to disk; memory-backed storage archives its retained bytes.
Archiving fails closed if the copy cannot be completed. The archive is
not a restoreable session or task-output backup. If later storage
creation fails, the old name may be unavailable; the archive remains.
Archive copies may consume disk space and temporarily hold the server
lock. No automatic archive retention/deletion is enabled; inspect and
remove them explicitly when no longer required. Runtime /tmp is not a
durable backup location across host cleanup/reboot.

stop and kill support --expect-instance INSTANCE, using distinct daemon
actions so older daemons cannot silently ignore the check. Name-only
legacy operations remain supported; callers should pin destructive
operations and use context tokens for execution. Existing read/follow
operations are still name-based, and a reader should reattach after
replacement. Generalized instance-pinned readers are not yet implemented.

An unbound session that reaches its startup deadline is quarantined
immediately; after a 10-second grace the daemon requests local launcher
stop and preserves history. A late prompt never reopens it. Observable
PTY closure triggers bounded local launcher cleanup; operator stop
requests TERM then KILL after the existing grace period. Reaping is
tracked separately from the stopped record. Daemon restart does not
signal numeric PIDs recovered from metadata. Cleanup targets the owned
local launcher, not arbitrary process trees or remote workloads. A
stalled network without observable closure is not automatically detected.

Only the existing explicitly verified saved-ancestor recovery is
supported for live uncertain contexts. Other ambiguous outcomes require
stop/replacement, not arbitrary rebind or replay. Existing configured
stopped-record TTL cleanup skips busy and unreaped sessions. No new
default TTL is enabled by this phase.
