#!/usr/bin/env bash
# Test lifecycle CLI in an isolated runtime directory, never the user's daemon.
set -Eeuo pipefail
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
bin=${SHELLI_BIN:-"$root/shelli"}
bin=$(realpath "$bin")
[[ -x $bin ]] || { echo "Build shelli first" >&2; exit 1; }
export TMPDIR
TMPDIR=$(mktemp -d "${SHELLI_TEST_TMP_ROOT:-/tmp}/shelli-lifecycle.XXXXXXXX")
cleanup() {
  local rc=$?
  trap - EXIT
  if "$bin" daemon stop --force >/dev/null; then
    rm -rf -- "$TMPDIR"
  else
    echo "Isolated daemon cleanup failed: $TMPDIR" >&2
    rc=1
  fi
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

export SHELLI_DAEMON_CONFIG="$TMPDIR/daemon.json"
(umask 077; printf '{"stopped_ttl":"1h"}\n' > "$SHELLI_DAEMON_CONFIG")

status() { "$bin" daemon status --json; }
status | grep -q '"running": false'
"$bin" daemon config --json | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["present"] and r["settings"]["stopped_ttl_seconds"]==3600'
"$bin" daemon doctor --json | python3 -c 'import json,sys; r=json.load(sys.stdin); assert not r["daemon"]["running"] and r["build_match"]=="not_running"'
status | grep -q '"running": false'
"$bin" daemon stop
status | grep -q '"running": false'
"$bin" daemon start
status | grep -q '"running": true'
"$bin" daemon doctor --json | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["build_match"]=="same" and r["config_match"]=="same"; assert len(r["daemon"]["build"]["sha256"])==64; assert r["daemon"]["configuration"]["settings"]["stopped_ttl_seconds"]==3600'
"$bin" daemon start
"$bin" create lifecycle-test --cmd 'bash --noprofile --norc -i'
status | grep -q '"active_sessions": 1'
if "$bin" daemon stop; then
  echo "FAIL: active session was not protected" >&2
  exit 1
fi
if "$bin" daemon restart; then
  echo "FAIL: restart did not protect active session" >&2
  exit 1
fi
status | grep -q '"active_sessions": 1'
printf '{"stopped_ttl":"2h"}\n' > "$SHELLI_DAEMON_CONFIG"
"$bin" daemon doctor --json | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["config_match"]=="different"; assert r["daemon"]["configuration"]["settings"]["stopped_ttl_seconds"]==3600'
if "$bin" daemon restart --force; then
  echo "FAIL: restart silently changed daemon settings" >&2; exit 1
fi
if "$bin" daemon restart --apply-config; then
  echo "FAIL: config apply did not protect active session" >&2; exit 1
fi
printf '{"unknown":true}\n' > "$SHELLI_DAEMON_CONFIG"
if "$bin" daemon restart --force --apply-config; then
  echo "FAIL: invalid configuration did not prevent restart" >&2; exit 1
fi
status | grep -q '"active_sessions": 1'
mkdir -m 755 "$TMPDIR/unsafe-data"
python3 - "$SHELLI_DAEMON_CONFIG" "$TMPDIR/unsafe-data" <<'PY'
import json,sys
with open(sys.argv[1],"w") as f:
    json.dump({"data_dir":sys.argv[2]},f)
PY
if "$bin" daemon restart --force --apply-config; then
  echo "FAIL: unsafe data directory did not prevent restart" >&2; exit 1
fi
status | grep -q '"active_sessions": 1'
printf '{"stopped_ttl":"2h"}\n' > "$SHELLI_DAEMON_CONFIG"
"$bin" daemon restart --force --apply-config
"$bin" daemon doctor --json | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["config_match"]=="same"; assert r["daemon"]["configuration"]["settings"]["stopped_ttl_seconds"]==7200'
status | grep -q '"active_sessions": 0'
status | grep -q '"stopped_sessions": 1'
"$bin" kill lifecycle-test
"$bin" daemon stop
status | grep -q '"running": false'
"$bin" daemon restart
status | grep -q '"running": true'
"$bin" daemon stop
printf '{"backend":"memory","max_output_bytes":4096}\n' > "$SHELLI_DAEMON_CONFIG"
"$bin" create memory-test --cmd 'bash --noprofile --norc -i'
"$bin" daemon doctor --json | python3 -c 'import json,sys; r=json.load(sys.stdin); s=r["daemon"]["configuration"]["settings"]; assert r["config_match"]=="same" and s["backend"]=="memory" and s["max_output_bytes"]==4096'
"$bin" kill memory-test
"$bin" daemon stop
printf '{"backend":"file","file_history_bytes":4096}\n' > "$SHELLI_DAEMON_CONFIG"
"$bin" create history-test --cmd 'bash --noprofile --norc -i'
# Never emit active control bytes to the actual test terminal.
"$bin" exec history-test --shell 'printf "\033]52;c;fixture\007\033[6n"' | python3 -c 'import sys; d=sys.stdin.buffer.read(); assert b"\x1b" not in d and b"\x07" not in d and b"\\x1b" in d and b"\\x07" in d,repr(d)'
"$bin" exec history-test --shell --raw 'printf "\033]52;c;fixture\007"' | python3 -c 'import sys; d=sys.stdin.buffer.read(); assert d==b"\x1b]52;c;fixture\x07",repr(d)'
"$bin" read history-test --cursor slow --json >/dev/null
"$bin" exec history-test --shell 'head -c 20000 /dev/zero | tr "\000" x; printf HISTORY-END' >/dev/null
"$bin" read history-test --all --json | python3 -c 'import sys,json; r=json.load(sys.stdin); assert r["position"]<=4096 and r["dropped_bytes"]>0 and "HISTORY-END" in r["output"],r["position"]'
"$bin" read history-test --cursor slow --json | python3 -c 'import sys,json; r=json.load(sys.stdin); assert r["dropped_bytes"]>0'
"$bin" info history-test --json | python3 -c 'import sys,json; r=json.load(sys.stdin); assert r["bytes_buffered"]<=4096 and r["output_dropped"]>0'
"$bin" kill history-test
"$bin" daemon stop
printf '{"audit_required":true,"audit_max_bytes":4096,"policy":{"require_guarded":true,"deny_sudo":true,"deny_docker":true,"deny_interactive":true,"max_sessions":2,"max_active_operations":1,"max_exec_seconds":10,"max_task_seconds":10,"max_context_depth":1}}\n' > "$SHELLI_DAEMON_CONFIG"
expect_denied() {
  local msg
  if msg=$("$@" 2>&1); then echo "FAIL: policy unexpectedly permitted operation" >&2; exit 1; fi
  [[ $msg == *"operation policy denied"* ]] || { echo "FAIL: unexpected denial: $msg" >&2; exit 1; }
}
expect_denied "$bin" create policy-legacy
for name in policy-a policy-b; do
  "$bin" create "$name" --guarded --expect-host "$(hostname)" --expect-user "$(id -un)"
  "$bin" context "$name" --wait-ready --bind --timeout 10 >/dev/null
done
expect_denied "$bin" create policy-c --guarded --expect-host "$(hostname)" --expect-user "$(id -un)"
expect_denied "$bin" exec policy-a --shell --timeout 11 'printf MUST_NOT_RUN'
expect_denied "$bin" exec policy-a --shell --detach --timeout 11 'printf MUST_NOT_RUN'
expect_denied "$bin" exec policy-a --shell --interactive --detach --timeout 5 'printf MUST_NOT_RUN'
# Docker denial is checked before any Docker probe. sudo may reject root
# independently, so exercise it only with a non-root initial identity.
expect_denied "$bin" enter policy-a --docker fixture --timeout 5
if [[ $(id -u) != 0 ]]; then expect_denied "$bin" enter policy-a --sudo --timeout 5; fi
"$bin" enter policy-a --shell --timeout 5
expect_denied "$bin" enter policy-a --shell --timeout 5
"$bin" leave policy-a --timeout 5
job=$("$bin" exec policy-a --shell --detach --timeout 8 'sleep 2; printf finished')
expect_denied "$bin" exec policy-b --shell --timeout 5 'printf MUST_NOT_RUN'
"$bin" task wait "$job" >/dev/null
[[ $("$bin" exec policy-b --shell --timeout 5 'printf healthy') == healthy ]]
"$bin" daemon status --json | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["audit_required"] and not r.get("audit_failed",False); assert r["configuration"]["settings"]["policy"]["max_sessions"]==2'
"$bin" kill policy-a
"$bin" kill policy-b
"$bin" daemon stop
printf '{"audit_required":true,"policy":{"allow_filesystem_writes":true}}\n' > "$SHELLI_DAEMON_CONFIG"
"$bin" create grant-test --guarded --expect-host "$(hostname)" --expect-user "$(id -un)"
"$bin" context grant-test --wait-ready --bind --timeout 10 >/dev/null
"$bin" machine probe grant-test --size 0 >/dev/null
get_pins() {
  mapfile -t pins < <("$bin" context grant-test --json | python3 -c 'import sys,json; r=json.load(sys.stdin); print(r["instance_id"]); print(r["generation"]); print(r["token"])')
  [[ ${#pins[@]} == 3 ]]
  pin_args=(--expect-instance "${pins[0]}" --expect-generation "${pins[1]}" --expect-context "${pins[2]}")
}
get_pins
"$bin" fs grant-write grant-test "${pin_args[@]}" --json | python3 -c 'import sys,json; r=json.load(sys.stdin); assert r["filesystem_write_granted"] and r["filesystem_write_grant_until"]'
if "$bin" fs grant-write grant-test "${pin_args[@]}"; then echo "FAIL: renewed active grant"; exit 1; fi
"$bin" fs revoke-write grant-test "${pin_args[@]}" --json | python3 -c 'import sys,json; assert not json.load(sys.stdin)["filesystem_write_granted"]'
"$bin" fs grant-write grant-test "${pin_args[@]}"
"$bin" enter grant-test --shell --timeout 5
"$bin" context grant-test --json | python3 -c 'import sys,json; assert not json.load(sys.stdin)["filesystem_write_granted"]'
if "$bin" fs grant-write grant-test "${pin_args[@]}"; then echo "FAIL: accepted stale grant pin"; exit 1; fi
"$bin" leave grant-test --timeout 5
"$bin" machine probe grant-test --size 0 >/dev/null
get_pins
"$bin" fs grant-write grant-test "${pin_args[@]}" --ttl 1
sleep 1.2
"$bin" context grant-test --json | python3 -c 'import sys,json; assert not json.load(sys.stdin)["filesystem_write_granted"]'
"$bin" kill grant-test
echo "PASS: isolated daemon lifecycle, policy, audit and context-pinned write grants"
