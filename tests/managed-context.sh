#!/usr/bin/env bash
# Phase 3A/3B regression. No sudo, Docker entry, or remote file modification.
set -Eeuo pipefail
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
bin=${SHELLI_BIN:-"$root/shelli"}
host=$(hostname)
user=$(id -un)
target=
while (($#)); do
  case "$1" in
    --teleport) target=$2; shift 2 ;;
    --expect-host) host=$2; shift 2 ;;
    --expect-user) user=$2; shift 2 ;;
    *) echo "Unknown option: $1" >&2; exit 2 ;;
  esac
done
[[ -x $bin ]] || { echo "Build shelli first" >&2; exit 1; }
if [[ -n $target && ! $target =~ ^[a-zA-Z0-9_.-]+$ ]]; then
  echo "Invalid Teleport target" >&2; exit 2
fi
a="managed-test-$$-$RANDOM-a"
b="managed-test-$$-$RANDOM-b"
created=()
cleanup() {
  local rc=$?
  trap - EXIT
  for name in "${created[@]}"; do
    "$bin" kill "$name" >/dev/null || rc=1
  done
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
fail() { echo "FAIL: $*" >&2; exit 1; }
expect_fail() {
  if "$@" >/dev/null 2>&1; then fail "unexpected success: $*"; fi
}
create() {
  local name=$1
  local -a opts=(--guarded --expect-host "$host" --expect-user "$user")
  if [[ -n $target ]]; then opts+=(--cmd "tsh ssh --no-relogin --request-mode=off -tt $target @SHELLI_BASH@"); fi
  "$bin" create "$name" "${opts[@]}"
  created+=("$name")
  expect_fail "$bin" exec "$name" --shell 'printf MUST_NOT_RUN'
  expect_fail "$bin" send "$name" 'printf MUST_NOT_RUN\n'
  expect_fail "$bin" exec "$name" 'printf MUST_NOT_RUN'
  expect_fail "$bin" clear "$name"
  echo "Waiting for guarded Bash; approve authentication if prompted..."
  if [[ $name == "$b" ]]; then
    local out
    out=$("$bin" context "$name" --wait-ready --bind --timeout 90 --json) || fail "wait-and-bind failed: $out"
    [[ $out == *'"state": "ready"'* && $out == *'"instance_id":'* ]] || fail "wait-and-bind did not verify context"
    "$bin" context "$name" --wait-ready --timeout 10 >/dev/null
    echo "PASS: $name bound using pinned readiness wait"
    return
  fi
  local out deadline=$((SECONDS+90))
  while ((SECONDS < deadline)); do
    if out=$("$bin" context "$name" --bind --json 2>&1); then
      [[ $out == *'"state": "ready"'* ]] || fail "bind did not report ready"
      echo "PASS: $name bound"
      return
    fi
    [[ $out == *'guarded Bash not ready'* ]] || fail "$out"
    sleep 1
  done
  fail "readiness deadline exceeded for $name"
}
create "$a"
create "$b"
expect_fail "$bin" context "$a" --bind
ta=$("$bin" context "$a")
tb=$("$bin" context "$b")
[[ -n $ta && -n $tb && $ta != "$tb" ]] || fail "context tokens not independent"
set +e
out=$("$bin" exec "$a" --shell --json --expect-context "$tb" 'printf MUST_NOT_RUN' 2>&1)
rc=$?
set -e
[[ $rc == 125 && $out == *'"guard_rejected": true'* && $out != *MUST_NOT_RUN* ]] || fail "cross-session token was not rejected"
echo "PASS: cross-session token rejected"
"$bin" exec "$a" --shell 'cd /; export SHELLI_MANAGED_TEST=alpha'
[[ $("$bin" exec "$b" --shell 'printf "%s" "${SHELLI_MANAGED_TEST-unset}"') == unset ]] || fail "environment leaked"
"$bin" exec "$a" --shell 'sleep 5' &
job=$!
deadline=$((SECONDS+3))
while ((SECONDS < deadline)); do
  status=$("$bin" context "$a" --json)
  [[ $status == *'"state": "executing"'* ]] && break
  sleep 0.1
done
[[ $status == *'"state": "executing"'* ]] || fail "did not observe executing state"
expect_fail "$bin" exec "$a" --shell 'printf MUST_NOT_RUN'
expect_fail "$bin" kill "$a"
[[ $("$bin" exec "$b" --shell 'printf independent') == independent ]] || fail "other session blocked"
wait "$job"
[[ $("$bin" exec "$a" --shell 'printf "%s:%s" "$PWD" "$SHELLI_MANAGED_TEST"') == /:alpha ]] || fail "state lost"
echo "PASS: concurrent sessions and isolated state"
"$bin" exec "$a" --shell 'PATH=/nonexistent'
set +e
out=$("$bin" exec "$a" --shell --json 'printf MUST_NOT_RUN' 2>&1)
rc=$?
set -e
[[ $rc == 125 && $out == *'"guard_rejected": true'* && $out != *MUST_NOT_RUN* ]] || fail "automatic context guard failed"
expect_fail "$bin" exec "$a" --shell true
[[ $("$bin" context "$a" --json) == *'"state": "uncertain"'* ]] || fail "missing quarantine"
[[ $("$bin" exec "$b" --shell 'printf healthy') == healthy ]] || fail "quarantine leaked to other session"
echo "PASS: automatic guard and isolated quarantine"
echo "All managed-context integration tests passed."
