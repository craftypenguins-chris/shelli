# Phase 7A: private outbound protocol and write admission grants

Phase 6 was validated on 2026-12-09 at 4c2d954: 17 suites passed,
zero failed/skipped, 113.6 seconds. Phase 7A implements prerequisites
for staged writes; **no remote file creation or replacement API yet**.

## Outbound binary diagnostic

    shelli machine upload-probe SESSION --from ./fixture.bin --json

The probe reads a regular local file of at most 4096 bytes and passes
its bytes to the remote Bash decoder in private rounds of at most 768
decoded bytes. All rounds run under one session lease and deadline.
Before dispatch the daemon checks every encoded command against the
3500-byte PTY frame limit. Each round has a fresh nonce, exact same-frame
guard, canonical base64, length and digest checks; the daemon checks
the decoded response against that round's original bytes. A final
private context probe verifies shell return. The client independently
verifies the combined result. CLI JSON exposes size/digest/identity,
not the bytes (data_base64 is null). This is an in-memory round trip,
not a remote upload to a path. No file is created remotely.

The diagnostic accepts --expect-host, --expect-user, --expect-context,
and an optional paired --expect-instance and --expect-generation.
Timeout 1–30 seconds applies to the whole operation. Capacity, audit
admission, and privilege checks still apply. No automatic retry.
Uncertain framing keeps private suppression latched and quarantines
the session. Verified producer errors fail without returning data.
Payloads are omitted from ordinary terminal history and local audit;
external transport/session recording may still record them. Do not
bypass recording policies. Only use disposable nonsensitive fixtures.

## Temporary filesystem API write grant

Default policy is deny. A deliberate startup configuration may allow
future filesystem write grants:

    {"policy":{"allow_filesystem_writes":true}}

This option does not itself grant any session write access. Inspect
the bound context using context SESSION --json. Explicitly pass its
instance_id, generation and token:

    shelli fs grant-write SESSION --expect-instance INSTANCE \
      --expect-generation GENERATION --expect-context TOKEN --ttl 300

Use the same pins with fs revoke-write SESSION to revoke. The default
grant lifetime is 300 seconds, allowed range 1–900 seconds. It is
shortened if an elevated ancestor has an earlier absolute deadline.
The grant is local API state, not a remote operation, and requires an
idle healthy bound context with its expected prompt already observed.
The next mutation API must independently verify the actual remote
context at dispatch and check authorization again before commit.

A grant is scoped to the current session instance and generation,
never inherited by a child or restored on leave. Expiration, privilege
expiry, uncertainty, and transport closure invalidate it. It is not
persisted across daemon restart or session replacement. No silent
renewal: an active grant must be explicitly revoked before another
grant. Strict audit requires durable admission recording before grant.
Revocation remains available with exact pins even if audit has failed.

Context JSON exposes filesystem_write_granted and, if active,
filesystem_write_grant_until. Policy is visible in daemon status.
Grant/revoke is available only through explicit CLI/RPC. Same-UID
processes can request grants if the daemon policy allows them; this
is not an independent human authentication mechanism or OS security
boundary. The agent must not grant itself permission or bypass denial.

## Next gate: staged create and replace

Implement same-directory private staging and explicit create-only or
version-checked replacement under one verified lease. Check grant,
context, staged digest, metadata, and external-writer conflict again
before publication. No implicit elevation, overwrite, retries, remote
directory recursion, or arbitrary cleanup. Preserve required metadata
or reject. Race-safe containment and true compare-and-swap against
noncooperating writers are not promised by shell-level checks.

Phase 7A regression pending. Existing machine fixtures exercise
outbound round trips across local, Teleport, sudo and Docker; unit
tests cover chunk boundaries, pin validation, default deny and grant
invalidation. Lifecycle integration tests exercise configured grants,
revocation, no renewal, transition invalidation and expiration.

### Phase 7A transport correction

Initial full regression at d43ea27 passed 16/17 suites; the privileged
sudo upload probe failed with uncertain completion. Authentication,
cooperative task control, local/remote upload probes and Go/race tests
passed. The old private command writer used a single nonblocking write,
which could fail on PTY backpressure or a short write. The new writer
uses bounded 512-byte attempts under the same exclusive lease, advances
only by the kernel-accepted count, and permits the PTY reader to drain
between attempts. Zero-progress retries are bounded by the original
operation deadline. No full command or accepted prefix is replayed.
Fatal write errors, lost context and timeouts still quarantine the
session; private capture stays latched. Task-control writes retain their
existing one-shot behavior. Round number and fixed transport/lease
errors are returned on uncertain completion without dumping the frame.
Short-write/backpressure unit tests added. Actual sudo failure cause
not independently established; full regression must validate correction.
