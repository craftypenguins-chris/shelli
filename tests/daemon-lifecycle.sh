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
echo "PASS: isolated daemon lifecycle, configuration, restart guards and diagnostics"
