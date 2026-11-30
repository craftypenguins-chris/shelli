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

status() { "$bin" daemon status --json; }
status | grep -q '"running": false'
"$bin" daemon stop
status | grep -q '"running": false'
"$bin" daemon start
status | grep -q '"running": true'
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
"$bin" daemon restart --force
status | grep -q '"active_sessions": 0'
status | grep -q '"stopped_sessions": 1'
"$bin" kill lifecycle-test
"$bin" daemon stop
status | grep -q '"running": false'
"$bin" daemon restart
status | grep -q '"running": true'
echo "PASS: isolated daemon lifecycle CLI"
