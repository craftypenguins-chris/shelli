#!/usr/bin/env bash
set -Eeuo pipefail
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
bin=$(realpath "${SHELLI_BIN:-$root/shelli}")
[[ -x $bin ]] || { echo "Build shelli first" >&2; exit 1; }
export TMPDIR
TMPDIR=$(mktemp -d /tmp/shelli-tasks.XXXXXXXX)
cleanup() {
  local rc=$?
  trap - EXIT
  if "$bin" daemon stop --force >/dev/null; then rm -rf -- "$TMPDIR"; else echo "Cleanup failed: $TMPDIR" >&2; rc=1; fi
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
fail() { echo "FAIL: $*" >&2; exit 1; }
expect_fail() { if "$@" >/dev/null 2>&1; then fail "unexpected success: $*"; fi; }
host=$(hostname); user=$(id -un); target=
while (($#)); do
  case "$1" in
    --teleport) target=$2; shift 2 ;;
    --expect-host) host=$2; shift 2 ;;
    --expect-user) user=$2; shift 2 ;;
    *) fail "unknown argument $1" ;;
  esac
done
[[ -z $target || $target =~ ^[a-zA-Z0-9_.-]+$ ]] || fail "invalid Teleport target"
opts=(--guarded --expect-host "$host" --expect-user "$user")
if [[ -n $target ]]; then opts+=(--cmd "tsh ssh -tt $target @SHELLI_BASH@"); fi
"$bin" daemon start
for name in task-a task-b; do
  "$bin" create "$name" "${opts[@]}"
  bound=0
  deadline=$((SECONDS+90))
  while ((SECONDS<deadline)); do
    if out=$("$bin" context "$name" --bind --json 2>&1); then bound=1; break; fi
    [[ $out == *'guarded Bash not ready'* ]] || fail "$out"
    sleep 0.2
  done
  ((bound)) || fail "not bound"
done
id=$("$bin" exec task-a --shell --detach 'cd /; export TASK_STATE=ok; printf first; sleep 8; printf last; exit_code=7; (exit "$exit_code")')
[[ $id =~ ^[a-f0-9]{32}$ ]] || fail "invalid ID: $id"
expect_fail "$bin" exec task-a --shell --detach true
expect_fail "$bin" exec task-a --shell true
expect_fail "$bin" enter task-a --shell
expect_fail "$bin" daemon restart
other=$("$bin" exec task-b --shell --detach 'printf other')
"$bin" task wait "$other"
[[ $("$bin" task output "$other") == other ]] || fail "parallel output"
expect_fail "$bin" task wait "$id" --timeout 1
status=$("$bin" task status "$id" --json)
[[ $status == *'"state": "running"'* ]] || fail "observer timeout stopped task"
partial=$("$bin" task output "$id")
[[ $partial == first ]] || fail "live output missing: $partial"
set +e
"$bin" task wait "$id" --json
rc=$?
set -e
[[ $rc == 7 ]] || fail "wrong exit $rc"
[[ $("$bin" task output "$id") == firstlast ]] || fail "completed output"
[[ $("$bin" task output "$id") == firstlast ]] || fail "second observer consumed output"
[[ $("$bin" exec task-a --shell 'printf "%s:%s" "$PWD" "$TASK_STATE"') == /:ok ]] || fail "shell state lost"
echo "PASS: detached execution, observer timeout, parallel sessions and known exit code"
pending=$("$bin" exec task-a --shell --detach 'sleep 30')
"$bin" daemon restart --force
status=$("$bin" task status "$pending" --json)
[[ $status == *'"state": "unknown"'* && $status == *'"output_available": false'* ]] || fail "restart did not preserve uncertainty"
status=$("$bin" task status "$id" --json)
[[ $status == *'"state": "completed"'* && $status == *'"exit_code": 7'* && $status == *'"output_available": false'* ]] || fail "completed metadata not retained"
expect_fail "$bin" task output "$id"
echo "PASS: restart preserves metadata and does not replay tasks"
echo "All daemon task integration tests passed."
