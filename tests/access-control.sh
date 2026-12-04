#!/usr/bin/env bash
# Isolated private-daemon checks. Never operates on the user's live daemon.
set -Eeuo pipefail
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
bin=$(realpath "${SHELLI_BIN:-$root/shelli}")
[[ -x $bin ]] || { echo "Build shelli first" >&2; exit 1; }
export TMPDIR
TMPDIR=$(mktemp -d "${SHELLI_TEST_TMP_ROOT:-/tmp}/shelli-access.XXXXXXXX")
runtime="$TMPDIR/shelli-$(id -u)"
cleanup() {
  local rc=$?
  trap - EXIT
  if [[ -d $runtime && ! -L $runtime ]]; then
    chmod 0700 "$runtime"
    if [[ -S $runtime/shelli.sock ]]; then
      "$bin" daemon stop --force >/dev/null || { echo "Isolated cleanup failed: $TMPDIR" >&2; exit 1; }
    fi
  fi
  rm -rf -- "$TMPDIR"
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
expect_fail() {
  if "$@" >/dev/null 2>&1; then echo "FAIL: unexpected success: $*" >&2; exit 1; fi
}
mkdir -m 0755 "$runtime"
expect_fail "$bin" daemon status
expect_fail "$bin" daemon start
chmod 0700 "$runtime"
printf preserve > "$runtime/shelli.sock"
chmod 0600 "$runtime/shelli.sock"
expect_fail "$bin" daemon start
[[ $(cat "$runtime/shelli.sock") == preserve ]]
rm -- "$runtime/shelli.sock"
"$bin" daemon start
[[ $(stat -c %a "$runtime") == 700 ]]
[[ $(stat -c %a "$runtime/shelli.sock") == 600 ]]
[[ $(stat -c %a "$runtime/daemon.lock") == 600 ]]
[[ $(stat -c %a "$runtime/security-audit.jsonl") == 600 ]]
"$bin" create access-test --cmd 'bash --noprofile --norc -i'
[[ $(stat -c %a "$runtime/data") == 700 ]]
[[ $(stat -c %a "$runtime/data/access-test.out") == 600 ]]
[[ $(stat -c %a "$runtime/data/access-test.meta") == 600 ]]
"$bin" kill access-test
"$bin" daemon stop
grep -q '"event":"daemon_start"' "$runtime/security-audit.jsonl"
grep -q '"event":"session_create"' "$runtime/security-audit.jsonl"
grep -q '"event":"daemon_shutdown"' "$runtime/security-audit.jsonl"
echo "PASS: isolated access-control CLI"
