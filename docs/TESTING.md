# Cumulative regression testing

Run from the repository checkout on Linux with Go (see go.mod), Bash,
Python 3, GNU coreutils and the usual Linux command-line utilities.
The runner builds its own binary from the checkout, not ./shelli, and
creates private short-lived local daemon runtimes under /tmp. It does
not restart the daemon you use for normal work or overwrite your binary.

## Test tiers

    bash tests/run-all.sh
    bash tests/run-all.sh --race
    bash tests/run-all.sh --jobs 1
    bash tests/run-all.sh --jobs 4
    bash tests/run-all.sh --remote --teleport HOST --expect-host FQDN --expect-user USER
    bash tests/run-all.sh --privileged --teleport HOST --expect-host FQDN --expect-user USER --container NAME
    bash tests/run-all.sh --full --teleport HOST --expect-host FQDN --expect-user USER --container NAME

Default: uncached Go tests, go vet, build, and every existing local CLI
integration script. Race adds a separate uncached Go race run. Remote
adds the four existing remote-capable scripts (ordinary user). Privileged
implies remote and additionally exercises managed fresh-auth sudo and
Docker transitions and the original unmanaged transition regression.
Full combines race, remote and privileged. There may be multiple real
authentication prompts. Approve only the explicitly authorized test
requests; the runner never supplies passwords, OTPs, or Duo responses.
MFA occurrence is not inferred from successful sudo. Remote tests need
an existing authorized Teleport login and an approved disposable target;
privileged tests need an existing approved running container. They do not
install software or alter remote files, but do start disposable shells
and processes. Use a test environment, not production.

Remote configuration may also be supplied with SHELLI_TEST_TELEPORT,
SHELLI_TEST_HOST, SHELLI_TEST_USER, SHELLI_TEST_CONTAINER. Configuration
alone never enables remote testing. No root/sudo is invoked locally by
the runner. The distinct-local-UID Go test skips as a non-root user, and
the simulated sudo-denial test skips as root. Run the distinct-UID test
separately in an authorized disposable Linux environment, not by running
the entire suite as root on a production system. Real Duo denial and
timeout remain separately approved manual scenarios.

## Parallel execution and authentication

Eight concurrent suites by default. Use --jobs 1 for sequential diagnosis
or --jobs N (1–64) to adjust the suite worker pool. Go build, tests, vet and
optional race checks may overlap; local integration begins after a successful
build. Remote integration additionally requires successful Teleport preflight.
Privileged suites always run individually after the worker pool has drained.
The worker count limits concurrent suites, not individual Go compiler processes
or remote SSH sessions created within a suite. Reduce it on a small host or
if Teleport connection limits cause contention.

Before running remote or privileged tiers, check tsh status and, if necessary,
complete tsh login interactively in your own terminal. The runner performs a
bounded, noninteractive SSH preflight (tsh ssh --no-relogin --request-mode=off
HOST true). A failed preflight is reported as a failure; remote and privileged
suites are skipped, while local tests continue. Test SSH launchers also disable
automatic relogin and access requests. The runner never supplies credentials
and does not bypass per-session authentication policies. A successful preflight
is not a guarantee that credentials remain valid throughout the run. A client
version that lacks these flags will fail the preflight; inspect its log.

## Results and isolation

The runner prints per-suite status, duration, log path and final totals.
Each run creates a private results directory under /tmp by default.
Use --log-dir DIRECTORY to change the parent; each invocation creates a
new subdirectory. results.json contains suite-level passed/failed/skipped
counts, individual exit codes and durations, selected worker count, total elapsed wall
clock time, and Go test-event counts
(including skipped tests). Go logs retain the original JSON event stream.
Tests continue after independent failures; CLI cases skip if the build
fails. Exit 0 means all selected suites passed, exit 1 means a failure,
exit 2 is invalid configuration, and exit 130 means interrupted. A
suite-level pass is not proof that every optional Go test executed.

Each CLI case runs in its own private TMPDIR with the temporary binary.
Scripts with their own nested isolation respect SHELLI_TEST_TMP_ROOT.
The runner attempts cleanup of only the test-owned daemons, with bounded
suite deadlines. It preserves the test runtime if cleanup cannot be
verified. Neither process termination nor local cleanup guarantees
termination of all remote processes. If a run was interrupted, review
the logs and any preserved directory. Logs can contain internal host
names, context identifiers and command output; keep them private.
Only local, nonprivileged logs are uploaded by the hosted CI workflow.

## Existing coverage

| Script | Coverage |
| --- | --- |
| agent-execution.sh | Original deterministic shell execution and explicit guards |
| daemon-lifecycle.sh | Local daemon start/stop/restart and active-session protection |
| access-control.sh | Private socket, file permissions and audit logging |
| managed-context.sh | Managed binding, isolation, guards and quarantine |
| managed-transitions.sh | Context stacks, sudo/Docker, expiry and recovery |
| managed-tasks.sh | Detached tasks, output streams, eviction and restart recovery |

All Go test packages run via go test ./...; individual shell scripts remain
directly runnable. Add new regressions to existing scripts or register new
scripts in LOCAL/REMOTE in run_all.py. The runner rejects unregistered or
missing top-level .sh scripts to avoid silently omitting coverage.

## CI

The managed-regression workflow runs the full local suite with race
detection and uploads the logs/results on feature-branch pushes and PRs
targeting main. The upstream ci.yml remains unchanged. Hosted CI has no
Teleport credentials or real MFA. A dedicated SSH/Docker fixture and
approved release-validation environment remain future work. Formatting
and broader static-analysis cleanup are separate from this runner.

Sequential local validation passed (9 suites, 0 failures, 7 skipped).
Full eight-worker validation passed on 2026-11-29 (17 suites, 0 failures,
0 skipped suites, 88.1s). Individual optional Go tests may still skip.
Hosted workflow execution remains unverified. Phase 4D extends the existing
managed-tasks and privileged managed-transitions suites with task-control
checks; full Phase 4D validation passed (17 suites, 90.0s, 211 Go test
pass events and one skip per normal/race run). Phase 4E adds private
binary payload and transcript privacy checks to the same cumulative
suites; these new checks await validation.

Phase 4E full regression passed (17 suites, 131.5s). Phase 5A adds startup
readiness, instance-pinned wait/bind, timeout and launcher-loss regression
coverage. The existing managed-context suite exercises the new CLI locally
and over Teleport. Phase 5A full validation is pending.

Phase 5A reported full regression passed (17 suites, 98.5s). Phase 5B
extends managed-context locally and over Teleport with stopped replacement,
archive verification, fresh identity and stale stop/kill checks. Go tests
cover binary archive preservation in both storage backends and startup
cleanup admission. New tests await full runtime validation.

Phase 5B full regression passed (17 suites, 104.0s, d676525). Phase 5C
extends existing suites with strict profile loading, resolved defaults,
profile replacement and real privileged default/override checks. OpenSSH
launcher construction is unit-tested; a real OpenSSH endpoint is not in
the current integration fixture. Phase 5C full validation pending.

Phase 5C full regression passed (17 suites, 118.8s, d79835c) after fixing the
integration assertion for timeout_seconds. Phase 5D adds isolated config
fixtures, schema and permissions tests, live daemon build/config diagnostics,
restart refusal and configured autostart. Full Phase 5D validation pending.

Phase 5D full regression passed (17 suites, 143.8s, 0c86e7b). Phase 5E
adds file history eviction and recovery tests, archive quota refusal, and
safe/raw CLI rendering with configured file cap in the existing lifecycle
suite. Full Phase 5E validation pending.

Phase 5E full regression passed (17 suites, 94.6s) after Teleport preflight
was resolved. Phase 5F extends configuration and lifecycle tests with
operation admission policy, capacity and audit rotation/failure coverage.
Full Phase 5F validation pending.

Phase 5F full regression passed (17 suites, 97.9s, 844573a). Phase 6 extends
Go tests and existing local/Teleport/privileged fixtures with read-only
filesystem operations, byte paths, verified downloads and private history
checks. Full Phase 6 regression pending.

Phase 6 full regression passed (17 suites, 113.6s, 4c2d954). Phase 7A
extends machine fixtures with private outbound binary round trips, and
lifecycle tests with temporary filesystem write grants. Full validation
pending.

Phase 7A first run (d43ea27): 16 passed, privileged-transitions failed
at sudo upload-probe, all Go/race/local/ordinary Teleport suites passed.
Private command dispatch now handles partial nonblocking writes under
one deadline; deterministic dispatch tests cover backpressure, partial
fatal writes and no replay. Full regression pending.

Phase 7A full regression passed (0b41199, 17/17, 112.9s). Phase 7B adds
write helper and physical frame tests, plus explicitly enabled isolated
write fixtures in local/remote managed tasks and privileged transitions.
Python 3 is required in those contexts. Only disposable temporary directory
fixtures are modified; no operator configuration is changed. Full regression
pending.

Phase 7B initial validation (4201e61): 12/17 passed. The helper passed
in go-test/go-race; the replacement frame was 3564 bytes (>3500), also
rejected before dispatch in all three write integration suites. Separate
commit scripts and compact literal-word encoding retain the 3500-byte
limit. Added frame length and quoting cases, exact conflict/denial checks,
and round-specific preflight byte diagnostics. Full regression pending.

Raw transport T1: targeted tests include TestRawProtocol*,
TestRawProbeBootstrapFrame, TestManagedRawProbe and
TestRawHelperRestoresOnFailure. Existing disposable machine fixtures
exercise raw-probe 0/256/65536 bytes in local/Teleport/sudo/Docker contexts,
with context, terminal restoration, digest and transcript assertions.
Explicit --disposable acknowledgement is required; no production targets.
Full regression and Phase 7B corrected write validation pending.

T1/7B run da02c9d: 16 passed, one failed, 114.9s. The privileged suite
passed sudo raw diagnostics and staged writes, then failed the Docker
256-byte raw ECHO header. Managed Docker exec now reserves an explicit
eight-byte Ctrl-^ detach sequence, and raw probe packets are preflighted
against it without removing any byte values from the fixture. Full
regression pending. See RAW-MACHINE-TRANSPORT.md for limitations.

80f91d4: all 17 suites passed (134.3s), including Docker T1 and 7B writes.
T2A adds TestStreamProtocol*, TestStreamProbeBootstrapFrame and
TestManagedStreamProbe, plus 256 KiB four-packet fixtures in the existing
local/Teleport/sudo/Docker machine suites. Includes reserved Docker escape
bytes as payload, exact receipt, terminal restoration and history checks.
T2A cumulative regression pending.

c47ed32: 17/17 passed (135.6s), T2A all contexts. T2B adds TestStreamPlanBoundaries, TestManagedStreamOptions and TestStreamFailureGateWorkerDeath, tests full gated bootstrap length, and expands all existing stream fixtures with hash and planned cancellation receipts. Local standalone PTY worker-death test passed; cumulative validation pending. Use only disposable sessions. Gate deliberately parks on worker failure; explicit session/process destruction required, no automatic retry.

c664bb8: 17/17 passed (150.5s), T2B all contexts. T2C adds TestStreamLiveCloseBoundary, TestManagedStreamLiveCancel and TestManagedStreamFailureStopsLauncher. The shared machine fixture now issues a live cancellation from a second CLI connection, verifies exact operation/context pins, accepted-prefix digest, acknowledged progress and terminal restoration, and rejects a completed operation's cancellation. Local failure fixture replaces Python in the disposable shell PATH with a worker-failing shim and checks that the local launcher is stopped. Full regression pending. Remote process cleanup after disconnection is not asserted.

4869905: T2C 17/17 passed (144.7s). T3A adds TestFilesystemStream* (bootstrap, fragmentation, corruption and digest close), runs TestFilesystemManagedRead for both backends including cross-backend metadata comparison and a 512-byte path with non-UTF-8 bytes on armored, and repeats the shared read-only integration fixture for both backends across local/Teleport/sudo/Docker. Inline writes remain covered unchanged. T3A full regression pending.

1ec42bb: T3A 17/17 passed (163.8s), both read backends in all contexts. T3B adds TestFilesystemArmoredWriteFrames (512-byte path and 4096-byte producer payload), TestFilesystemArmoredWriteLongPath (create/replace/stale conflict/privacy), TestFilesystemArmoredWriteRevokedAfterStage (local disposable Python shim pauses after staging; revoke before append; assert no destination or stage and healthy context). Shared filesystem-write fixture now runs both backends in local/Teleport/sudo/Docker contexts, checking the backend receipt, no grant, conflicts, replacement, cleanup and privacy. Full T3B regression pending. No remote cleanup guarantee on connection loss.

42e2d9f: T3B validated (17/17, 183.9s). T4A adds TestFilesystemTransactionBootstrap, TestFilesystemTransactionReceipts, TestFilesystemTransactionRejectsUnexpectedReceipts and TestFilesystemTransactionSingleHelper (one outer worker, three fixed subprocesses with the same parent). Grant revocation fixture now pauses after either stage or append and checks stage size, no publication, cleanup and healthy context. Existing both-backend integration fixtures run unchanged across local/Teleport/sudo/Docker. Standalone PTY synthetic-child transaction sequence checks passed; cumulative regression pending.

6340cb7: T4A validated (17/17, 184.0s). T4B1 adds TestFilesystemBulkWrite for maximum 1 MiB create, 32 KiB+17 replacement, oversize rejection, receipt and privacy, and checks manifest chunk digests at maximum size/path. Shared integration fixture adds a 128 KiB+6 armored create/download byte comparison in all four contexts. Standalone helper with synthetic children passed 32 packets, cleanup and bad digest rejection; 20s timeout insufficient in that fixture, 90s passed. Full regression pending.

e57b837: T4B1 17/17 passed (199.9s). T4B2 adds TestFilesystemDownloadManifest (maximum byte path and size, 19 producers, bootstrap cap), TestFilesystemPersistentDownload (empty and 1 MiB, byte-exact results and one foreground helper per transfer), TestFilesystemDownloadConflict (fixture changed after first range, verified conflict and healthy context). Shared filesystem integration now checks empty/stale downloads for both backends, and the existing bulk write/download fixture exercises the persistent armored download in all contexts. Full regression pending.
