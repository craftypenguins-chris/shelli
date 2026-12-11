# Raw PTY machine transport — plan and decision record

The existing local Unix socket is not the bottleneck. The inline machine
protocol passes a whole guarded shell command through a remote terminal,
with a conservative 3500-byte physical-line ceiling. Linux canonical input
can truncate a line at 4096 bytes including newline; interactive Readline
may use noncanonical input but not every nested relay is equivalent.
Splitting a write syscall does not solve canonical line truncation.

Decision: retain the local daemon/socket, persistent Bash, exact context
pins, and explicit sudo/Docker transitions. Add a negotiated foreground
machine helper within the current shell. No second SSH connection, remote
listener, service installation, credentials, or implicit elevation.
Do not silently select a different backend or bypass transport recording.

## T1 — bounded raw protocol diagnostic

- Reserve the same exclusive managed-session lease and admission audit used
  by private machine operations. Require an idle bound context; pin instance,
  generation and exact shell identity. No ordinary command/task/transition
  is admitted while the helper owns the PTY.
- Check Python 3 and save the terminal's stty -g representation privately.
  Launch the daemon-owned, hash-checked helper in one bounded guarded command.
  Save actual termios settings, set raw mode on the helper's terminal, and
  negotiate protocol readiness before sending a payload.
- Binary packet: ASCII SLR1, 32 ASCII hex operation nonce, one-byte message
  kind, big-endian uint32 sequence and length, 32 raw SHA-256 bytes, then
  exactly length bytes. Maximum 65536 bytes per packet. Fixed protocol
  sequence READY, PROBE/ECHO, CLOSE/ACK; no arbitrary code or file RPC.
  Validate the entire header, sequence, size and digest; no resynchronizing
  through untrusted binary data. The helper accepts only a deterministic
  synthetic probe, not file data. A bounded accumulator receives before
  history or marker processing. Route only post-protocol shell output to
  the ordinary completion/prompt parser.
- Partial nonblocking PTY writes use the exact unsent suffix under the
  lease/deadline; never replay accepted bytes or commands. Read and write
  both have finite deadlines, no automatic retry. Helper restores termios
  in finally on normal exit or catchable failure. After close ACK require
  outer completion, exact prompt, original stty -g and exact context.
- If the stream is malformed, helper disappears, timing is uncertain, or
  restoration fails, latch privacy suppression and quarantine. Do not
  type recovery commands into a possibly raw or unverified terminal.
  Destroy/recreate the disposable session explicitly. SIGKILL, transport
  loss, nested PTY relay behavior and late bytes cannot be guaranteed
  recoverable. No claim of arbitrary binary input safety after helper death.
  T1 is a diagnostic using fixed nonsensitive synthetic data only.
- Measure 0 bytes, all byte values, and 64 KiB in a single packet (larger
  than the canonical input line). Test local, SSH where available,
  Teleport, sudo and Docker. Assert digest, byte equality, termios restore,
  shell return, no transcript changes, and busy/identity/size rejection.
  Test split header/body, bad nonce/type/sequence/hash/length and truncated
  packets in unit tests. External Teleport recording remains in effect;
  obtain approval for protocol testing on managed targets.

## T2 — production helper protocol

After T1 full regression: design robust failure containment before arbitrary
outbound data (e.g. separate clean stream or shell-safe armored requests
over raw mode, authenticated close, fail-stop supervisor; raw bytes falling
through to a parent shell are not acceptable). Bind helper identity/version
and lifetime to the context. Add structured request/response types, bounded
streaming, progress, explicit close/cancel and verified cleanup. No remote
mutation until this gate passes. The helper runs for an exclusive transaction
or explicit bounded machine lease, not indefinitely in an idle terminal.
No transparent fallback on ambiguous transport failure.

## T3 — filesystem migration

Port stat/list/range/checksum and staged write primitives to the helper.
Keep descriptor-relative path checks, exact version and digest checks, explicit
write grants, audit admission and commit gate. Preserve create-only no-replace,
conditional atomic rename and unknown-outcome semantics. Validate same-context
writes, revocation, conflict, interrupted commit, metadata rejection and
cleanup. Retire helper compression and per-chunk Bash invocation on the new
backend. Keep inline backend as an explicitly selected compatibility option,
not a silent fallback. Existing Phase 7B remains unvalidated until its tests pass.

## T4 — scale and editor integration

Benchmark 1/10/100 MiB with bounded memory and latency; add bulk streaming,
then read-only mount/MCP and editor integration. Continue Phase 7C metadata
and Phase 7D patching on validated transport. Do not claim a native POSIX
filesystem or binary-transparent SSH relay until tested.

T1 implementation status: committed; full regression pending. T2–T4 planned only.

## Running the T1 diagnostic

    shelli machine raw-probe SESSION --disposable --size 65536 --json

The CLI also accepts the same host/user/context and paired instance/generation
pins as the private upload probe. Only the size and fixed fixture are accepted;
JSON returns receipt metadata after independent client verification. The
explicit --disposable acknowledgement is not proof that the session is
isolated: use a dedicated test session, never a live production terminal.
Requires Python 3 standard library (tty, termios, hashlib, struct, signal,
zlib, base64) in the active context and stty. Only the short hash-verified
bootstrap and private settings/context commands are constrained to 3500
bytes. The 65536-byte synthetic packet itself is not a command line.
The helper restores settings on catchable errors, including SIGALRM,
SIGTERM, SIGHUP and SIGINT. A malformed stream never triggers a retry or
fallback. An uncatchable termination or relay exit during a binary send
can leave bytes in an unexpected shell; T1 permits fixed synthetic fixtures
only. Arbitrary data, production filesystem mutation and permanent machine
leases are deliberately deferred until failure containment is designed and
validated. No filesystem backend has switched to raw transport yet.

Standalone Linux PTY helper check: 0, 256 and 65536 bytes round-tripped
exactly; termios restored; malformed request restored settings on failure.
Integrated daemon tests and all remote relay results remain pending.

### T1 Docker relay correction

First full run at da02c9d: 16/17 suites passed (114.9s). Local,
Teleport and sudo raw round trips, Go/race tests and staged writes passed.
Docker accepted the empty raw probe but rejected the 256-byte probe at ECHO
with a header mismatch. The fixture contains the default Docker exec -it
detach escape (0x10 0x11, Ctrl-P Ctrl-Q). This is a likely explanation,
not independently proven by the log. Docker handles detach sequences outside
the container's termios settings. See Docker's exec --detach-keys documentation
and moby/term escapeProxy.

Managed Docker entry now explicitly sets --detach-keys to eight consecutive
Ctrl-^ (0x1e) bytes, per exec only. Unmanaged sessions and global Docker
configuration are unchanged. The diagnostic preflights both complete outbound
packets, including headers, digests and boundary-spanning matches, and rejects
an intersection with that reserved sequence before dispatch. The synthetic
fixture still includes all 256 byte values, including Ctrl-P Ctrl-Q. A new
unit test verifies this and the reserved sequence. The usual way to leave a
managed Docker context remains shelli leave, not a detach keystroke.

This is not a guarantee of arbitrary binary transparency. Any reserved escape
sequence can occur in arbitrary data. T2 must use a negotiated relay-safe
encoding or clean byte stream with failure containment before enabling
arbitrary outbound data. Do not reuse the T1 probe as an upload API.
Full Docker and cumulative validation pending.

## T1 validated; T2A armored multi-packet foundation

At 80f91d4 on 2026-12-09, all 17 cumulative suites passed, zero failed/skipped,
134.3s (results-kjsgrgco). Raw 64 KiB probes and Phase 7B staged writes
passed in local, Teleport, sudo and Docker contexts. The reserved Docker
detach correction passed; T1 remains diagnostic-only.

T2A implements `machine stream-probe SESSION --disposable --from FILE --json`.
One guarded foreground helper handles up to 256 KiB in 64 KiB decoded chunks.
The entire request and response wire uses only ASCII letters, digits, hyphen
and underscore. Header SLA2 + nonce(32) + kind(1) + sequence(8 hex) + length
(8 hex) + SHA-256(64 hex) = 117 bytes, followed by canonical unpadded
base64url data. READY R0, P/D chunks starting at 1, Q/A close with the
aggregate SHA-256. No newline, shell syntax or control characters are
introduced by arbitrary input, including Docker detach sequences. The helper
checks the header, exact expected sizes, canonical encoding and digest;
the daemon incrementally matches the exact expected response. Only one
packet is outstanding, using the existing nonblocking partial-write lease.
Bootstrap is hash checked and still bounded to 3500 bytes. Final ACK,
outer completion, prompt, settings comparison and context verification are
required. No remote file mutation or arbitrary code is accepted. Client
validates the entire bounded receipt and emits only metadata.

T2A mitigates relay escape and control-character injection on helper failure;
it does not guarantee safe continuation or prevent shell input accumulation,
remote shell history, external recording, unusual readline bindings or
relay-specific printable escape handling. A failure quarantines the session;
no new input, retry, fallback or recovery command is sent. Use disposable
sessions with nonsensitive fixtures only; this is not a production transfer
API. T2B will address helper-failure containment, verified cancellation and
structured operations; T3 migrates filesystem APIs only after validation.
T2A integrated regression pending.

## T2A validated; T2B foreground containment and structured diagnostics

T2A validated at c47ed32 on 2026-12-09: all 17 suites passed, zero failed or skipped, 135.6s (results-kd2cjhuc). All four context types passed the armored stream fixture.

T2B adds a foreground Bash subshell failure gate around the fixed Python worker. If that worker returns unsuccessfully (including worker SIGKILL), the gate attempts raw/no-echo settings, emits a nonce-bound failure indication, and parks while consuming and discarding terminal input in bounded reads. It does not return a prompt or evaluate received bytes. A local disposable PTY experiment confirmed that a killed worker did not release the gate or execute a subsequently submitted harmless sentinel command. This is not an independent sandbox: simultaneous destruction of the gate, job-control/relay failure, or transport loss can defeat containment; remote cleanup after disconnection is not guaranteed. Failure leaves the session quarantined, and the operator must destroy/recreate it. Do not use this diagnostic against production sessions or with sensitive data. A parked gate may remain until the underlying session/process is terminated; never type recovery commands into it.

The helper now supports fixed echo and hash operations. `--operation hash` returns only per-packet and aggregate digest receipts (no echoed payload). `--cancel-after N` performs planned cancellation after N acknowledged packets, including N=0; C/K packets carry the accepted-prefix digest. Cancellation is not asynchronous, does not use terminal Ctrl+C, and no unsent suffix is transmitted. Success/cancellation both require exact receipts, close, verified terminal restoration and original context. No generic remote commands, filesystem paths or mutations are accepted by this protocol. Existing filesystem APIs still use their validated inline backend. Full Go and cumulative integration validation pending; next gate is live cancellation/cleanup and structured filesystem migration, not arbitrary raw command execution.

## T2B validated; T2C live control and local failure lifecycle

T2B validated at c664bb8 on 2026-12-09: all 17 suites passed, zero failed/skipped, 150.5s (results-63w5w5t7). The full gated bootstrap measured 2485 bytes; the worker-death fixture passed, and all four context types passed echo/hash/planned cancellation.

T2C adds `machine stream-status SESSION [OPERATION_ID] --json` and `machine stream-cancel SESSION OPERATION_ID --expect-instance ID --expect-generation N --json`. The status is one bounded in-memory metadata record per session, replaced at the next admitted stream and lost on daemon restart/session deletion. It records starting/transferring/closing/verifying/completed/cancelled/failed/uncertain, acknowledged bytes and packets, cancellation request, terminal restoration, and local launcher stop/cleanup state. Status never returns payloads or the context token. A cancellation request uses a separate socket connection, matches the exact operation and active context, and latches under the lease lock. At most one already-admitted packet can complete after cancellation admission; no additional data packet is admitted. The expected close response is changed only at a verified packet boundary; cancellation verifies the accepted prefix digest, original terminal settings, and original shell context. The initial synchronous probe returns the verified cancellation receipt. No asynchronous detach, replay, or terminal Ctrl+C. Once close is admitted, cancellation is denied. Preplanned cancellation remains available. No arbitrary RPC or filesystem migration yet.

For an uncertain disposable armored stream, the daemon now stops its owned local launcher, closes the PTY and preserves the stopped session metadata; it never types into a failed gate. `launcher_stop_requested` means the local stop was requested, and `launcher_cleanup_pending` indicates local reaping remains outstanding. Neither proves remote worker or gate termination. Remote cleanup after relay loss still cannot be guaranteed; no remote PID signaling or unverified recovery. A disconnected observer does not itself cancel the operation; the original finite deadline still applies. T1 raw diagnostics retain their existing failure behavior. Use only nonsensitive disposable fixtures. T2C implementation committed; full Go compile, local and nested runtime validation pending.

## T2C validated; T3A read-only backend

T2C validated at 4869905 on 2026-12-09: 17/17 suites, zero failures or skips, 144.7s (results-h5pknim3). Live cancellation, progress, failure stop and all previously validated contexts passed.

T3A implements an explicit `--backend armored-pty-v2` for fs capabilities, stat, ls, read, checksum and download. The default remains inline-gnu; the distinct RPC prevents silently falling back or mislabeling a result on an older daemon. The daemon validates the FSRequest and constructs the existing fixed GNU read-only producer. The producer is passed through the armored P packet, not embedded in the physical launch line; its SHA-256 is pinned independently in the bounded bootstrap. The helper verifies that pin and runs only that daemon-generated producer in a separate noninteractive Bash with disconnected stdin, suppressed stderr and no startup files. LC_ALL=C, pipefail, byte paths and GNU metadata representation are retained. No client-supplied command or producer field is accepted. The child has a bounded stdout receipt and the helper attempts cleanup of its own child process group on failure. This is not a remote sandbox or proof of remote cleanup after transport loss.

F1 contains one variable response of at most 65536 decoded bytes. The daemon validates its exact nonce/type/sequence/length/digest and canonical base64url representation before accepting any data. Q2/A2 binds the response digest to close, followed by verified terminal restoration and exact shell context. Known filesystem errors return through the existing envelope. Uncertain armored transport quarantines and stops the owned local launcher; no retry or fallback. There is no live stream-cancel control for these short read-only RPCs yet. Existing path race and metadata limitations are unchanged; no new write capability. Read-only limits remain 60 KiB per read, 1 MiB file size and 1000 entries. Download still uses bounded independent operations; this is transport migration, not yet a persistent filesystem transaction or performance improvement claim. T3A regression pending; T3B will migrate staged writes with the existing grant/commit checks, followed by bulk streaming.

## T3A validated; T3B armored staged writes

T3A validated at 1ec42bb on 2026-12-09: all 17 suites passed, zero failed/skipped, 163.8s (results-qr2dyigi). Both read-only backends and the 512-byte non-UTF-8 path passed. The local read test took 4.21s inline and 8.25s armored; these are regression timings, not a throughput benchmark.

T3B adds explicit `fs write --backend armored-pty-v2`. Inline remains the default and retains its 384-byte append chunks. The armored path uses the same existing staged-write transaction, exact instance/generation/context pins, write grant, single writer reservation, descriptor-relative Python operations, conditional replacement, no-replace create, final commit admission audit, verified cleanup and result digest. Every stage/append/commit/cleanup producer is preflighted before mutation; the bootstrap pins its digest and the complete source travels in the armored packet rather than the command line. The 4096-byte file limit is unchanged, but one append can now carry all 4096 bytes. The capability check remains inline and bounded. Each armored round negotiates and restores a helper under the same exclusive transaction lease; this is not yet a persistent helper across all rounds. The write backend is selected by a distinct RPC and confirmed in the receipt. No silent fallback.

Grant and policy are checked under the daemon lock for every partial mutation packet write, including the final bytes. Once the entire packet is dispatched, authorization cannot recall the remote operation. If the grant is lost before a new round is admitted and the context remains healthy, the transaction can reject and clean up its pinned stage without a write grant. Authorization lost during an ambiguous dispatch or any uncertain receipt produces OUTCOME_UNKNOWN; the armored path quarantines/stops its owned local launcher, never retries or types into an uncertain terminal, and reports the possible staging path for inspection. Remote cleanup after connection loss and external true compare-and-swap remain unguaranteed. The original metadata restrictions remain unchanged. T3B validation pending. T4 will address persistent transactions, larger transfers and measured throughput; 7C/7D remain separate metadata/patch gates.

## T3B validated; T4A persistent staged-write transactions

T3B validated at 42e2d9f on 2026-12-09: 17/17 suites, zero failed/skipped, 183.9s (results-e3ust0wv). Both write backends, 512-byte paths, full 4096-byte append and revocation after staging passed across the cumulative suite. The T3B append producer measured 7571 bytes and its bootstrap 2831 bytes.

T4A retains the explicit armored backend name and RPC, replacing its per-round transport helper with one foreground helper per transaction. Before any mutation, the daemon generates a bounded (32 KiB maximum) JSON manifest of four fixed argv lists: stage S, append W, commit C, cleanup D. Paths and write data are encoded by the existing daemon-owned generators; no client code is accepted. The bootstrap independently pins the manifest SHA-256. The helper acknowledges the manifest H1 without executing anything. Each one-byte operation trigger has a separate sequence and digest; only permitted state transitions are accepted. Parent/stage identities are taken from the stage receipt and inserted into the remaining argv slots, not supplied by later packets. The existing Python filesystem producers run as child processes, without a shell evaluating argv, while the foreground worker and terminal settings remain unchanged across rounds. Empty files skip W. Commit still requires a fresh daemon audit admission and an active grant; every partial mutation trigger dispatch rechecks the grant under the daemon lock. Known pre-dispatch grant loss allows pinned cleanup; an ambiguous dispatch remains OUTCOME_UNKNOWN, fail-stop, no replay. The variable receipt parser accepts only the expected sequence, at most 1024 decoded bytes, and rejects unsolicited data between triggers. Close authenticates the SHA-256 of the manifest followed by each receipt's raw SHA-256 digest, then verifies shell completion, terminal settings and exact context. The manifest is inert before a trigger. No remote helper installation or new SSH channel. One foreground worker, not one OS process: the fixed stage/append/commit/cleanup children still start separately.

T4A does not increase the 4096-byte file limit or change metadata policy, default backend, read-only transport, cleanup-on-disconnect guarantees or external CAS limitations. A single transaction deadline remains in force. Bootstrap is preflighted at <=3500 bytes for the actual context before side effects. Reconstructed bootstrap check was approximately 3302 bytes; exact integration measurement pending. Standalone PTY synthetic-child checks passed for inert close, stage/append/commit, stage/cleanup, stage/append/cleanup and empty-style stage/commit. T4A regression pending. T4B will address bounded bulk upload/download and throughput measurements after this gate.

## T4A validated; T4B1 bounded multi-packet upload

T4A validated at 6340cb7 on 2026-12-09: 17/17 suites, zero failed/skipped, 184.0s (results-zlxtw498). The transaction bootstrap measured 3232 bytes, manifest 14321 bytes; single-helper and both revocation tests passed. Long-path write regression was 2.93s versus 5.49s in the previous run (not a controlled benchmark).

T4B1 separates file size from packet size: inline writes stay at 4096 bytes, armored writes accept up to 1048576 bytes in 32768-byte data chunks. The manifest carries fixed argv templates, total size and each chunk's SHA-256, not file data. W packets carry an operation byte and one chunk; the helper validates the independently pinned chunk digest and expected length/offset, supplies only the fixed append argv slots, and allows commit only after the entire size was accepted. Final staged content hash/size and existing conditional-replacement checks remain mandatory. Maximum 32 append packets, one foreground worker, separate write-grant checks on every partial mutation dispatch. Known boundary revocation permits pinned cleanup; ambiguous partial dispatch remains OUTCOME_UNKNOWN with no automatic retry. The armored overall deadline can be up to 120s, default 120s in CLI for files above 4 KiB unless explicitly overridden, still subject to policy/context/grant. The bootstrap remains preflighted to 3500 bytes. The local JSON API still buffers the bounded file in memory and the append subprocess receives base64 in argv (visible to authorized OS process inspection); this is not yet unbounded streaming or a secret-transfer API. Read/download limits and backend defaults remain unchanged. Standalone synthetic-child PTY test of 1 MiB in 32 chunks passed with a 90s budget; a 20s budget timed out. Partial cleanup and independently pinned digest rejection also passed. Full T4B1 regression pending. Next: persistent downloads, then larger bounded local streaming/throughput.

## T4B1 validated; T4B2 persistent downloads

T4B1 validated at e57b837 on 2026-12-09: all 17 suites passed, zero failures/skips, 199.9s (results-qm92bq15). The 1 MiB bulk-write test including replacement took 4.73s, and the max-size write bootstrap measured 3436 bytes. Both revocation tests passed.

T4B2 retains the existing 1 MiB download limit and explicit armored-pty-v2 backend. The CLI performs its initial stat and pins the instance, context generation and version; one subsequent exclusive download RPC handles all 60 KiB ranges and final checksum. A compressed bounded manifest of fixed daemon-generated read/checksum producers is independently SHA-256-pinned in the bootstrap. The worker checks the compressed digest and bounded decoded size, then executes one fixed producer per sequenced read trigger. No client source, paths outside the validated request, or mutation operation is accepted. Per-range metadata/version and size are verified by the daemon; final independently computed remote checksum must equal the assembled bytes. The receipt parser retains the 64 KiB filesystem response cap, the 1 KiB cap for write receipts, and rejects unsolicited data. Known conflicts close and restore the helper without returning partial file bytes. Uncertain transport stops the owned launcher and quarantines the context; no replay or fallback. Aggregate manifest/receipt digest, terminal restoration and exact context are verified before returning success. The client independently checks pins, metadata, size and digest and the CLI keeps same-directory no-replace local publication. Empty files still receive checksum verification. The existing total 120s download budget applies, with --timeout (1–30s) controlling the initial stat RPC and remaining budget passed to the persistent download RPC, subject to daemon policy. Inline download behavior remains unchanged.

This is one foreground helper for the transfer, not one subprocess: GNU producer children still launch for each range/checksum. The initial stat is a separate RPC; the local JSON result still buffers at most 1 MiB. External writers are not locked and this is not a snapshot or true atomic read. Larger streaming local API, more efficient native file descriptor transfer and controlled throughput benchmarks remain future gates. T4B2 validation pending.
