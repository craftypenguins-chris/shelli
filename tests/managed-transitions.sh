#!/usr/bin/env bash
# Local or explicitly approved Teleport transition fixtures. No file changes.
set -Eeuo pipefail
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
bin=${SHELLI_BIN:-"$root/shelli"}
host=$(hostname)
user=$(id -un)
target= container= sudo_mode=0 fresh=0
while (($#)); do
  case "$1" in
    --teleport) target=$2; shift 2 ;;
    --expect-host) host=$2; shift 2 ;;
    --expect-user) user=$2; shift 2 ;;
    --sudo) sudo_mode=1; shift ;;
    --fresh-auth) fresh=1; shift ;;
    --container) container=$2; shift 2 ;;
    *) echo "Unknown option: $1" >&2; exit 2 ;;
  esac
done
[[ -x $bin ]] || { echo "Build shelli first" >&2; exit 1; }
[[ -z $target || $target =~ ^[a-zA-Z0-9_.-]+$ ]] || exit 2
(( ! fresh || sudo_mode )) || { echo "--fresh-auth requires --sudo" >&2; exit 2; }
name="transition-test-$$-$RANDOM"
created=0
cleanup() {
  local rc=$?
  trap - EXIT
  if ((created)); then
    if ! "$bin" kill "$name" >/dev/null; then
      echo "Cleanup failed; inspect disposable session $name" >&2
      rc=1
    fi
  fi
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
fail() { echo "FAIL: $*" >&2; exit 1; }
expect_fail() { if "$@" >/dev/null 2>&1; then fail "unexpected success: $*"; fi; }
opts=(--guarded --expect-host "$host" --expect-user "$user")
if [[ -n $target ]]; then opts+=(--cmd "tsh ssh -tt $target @SHELLI_BASH@"); fi
"$bin" create "$name" "${opts[@]}"
created=1
deadline=$((SECONDS+90))
bound=0
while ((SECONDS < deadline)); do
  if out=$("$bin" context "$name" --bind --json 2>&1); then bound=1; break; fi
  [[ $out == *'guarded Bash not ready'* ]] || fail "$out"
  sleep 1
done
((bound)) || fail "initial Bash not ready"
initial=$("$bin" context "$name")
expect_fail "$bin" leave "$name"
"$bin" exec "$name" --shell 'cd /; export SHELLI_PARENT=original'
"$bin" enter "$name" --shell
child=$("$bin" context "$name")
[[ $child != "$initial" ]] || fail "nested shell reused parent token"
"$bin" exec "$name" --shell 'export SHELLI_PARENT=child'
"$bin" enter "$name" --shell
"$bin" context "$name" --tree
"$bin" leave "$name"
[[ $("$bin" context "$name") == "$child" ]] || fail "wrong child restored"
"$bin" leave "$name"
[[ $("$bin" context "$name") == "$initial" ]] || fail "wrong initial restored"
[[ $("$bin" exec "$name" --shell 'printf "%s:%s" "$PWD" "$SHELLI_PARENT"') == /:original ]] || fail "parent state lost"
echo "PASS: nested shells and exact parent restoration"
if ((sudo_mode)); then
  sudo_opts=(--sudo --timeout 120)
  if ((fresh)); then sudo_opts+=(--fresh-auth); fi
  echo "Requesting sudo on approved target; approve Duo externally if prompted."
  "$bin" enter "$name" "${sudo_opts[@]}"
  [[ $("$bin" exec "$name" --shell 'id -u') == 0 ]] || fail "not root"
  echo "PASS: root identity verified (MFA occurrence is not inferred)"
fi
parent=$("$bin" context "$name")
if [[ -n $container ]]; then
  [[ $container =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]*$ ]] || fail "invalid container name"
  expected=$("$bin" exec "$name" --shell "command docker exec $container hostname")
  "$bin" enter "$name" --docker "$container"
  [[ $("$bin" exec "$name" --shell hostname) == "$expected" ]] || fail "unexpected container hostname"
  "$bin" context "$name" --tree
  "$bin" leave "$name"
  [[ $("$bin" context "$name") == "$parent" ]] || fail "wrong Docker parent restored"
  echo "PASS: Docker entry and exact parent restoration"
fi
if ((sudo_mode)); then
  "$bin" leave "$name"
  [[ $("$bin" context "$name") == "$initial" ]] || fail "wrong sudo parent restored"
  [[ $("$bin" exec "$name" --shell 'id -un') == "$user" ]] || fail "unexpected parent user"
  echo "PASS: sudo parent restored"
fi
# Only exit a disposable nested Bash, never the container or remote service.
"$bin" enter "$name" --shell
"$bin" exec "$name" --shell 'TMOUT=1'
sleep 3
set +e
out=$("$bin" exec "$name" --shell --json 'printf MUST_NOT_RUN' 2>&1)
rc=$?
set -e
[[ $rc == 125 && $out == *'"guard_rejected": true'* && $out != *MUST_NOT_RUN* ]] || fail "unexpected child exit not rejected: $out"
[[ $("$bin" context "$name" --json) == *'"state": "uncertain"'* ]] || fail "missing quarantine"
expect_fail "$bin" leave "$name"
echo "PASS: unexpected child exit cannot fall through"
echo "All managed-transition integration tests passed."
