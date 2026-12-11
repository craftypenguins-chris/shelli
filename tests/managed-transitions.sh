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
profile_file=
cleanup() {
  local rc=$?
  trap - EXIT
  if [[ -n $profile_file ]]; then rm -f -- "$profile_file"; fi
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
if [[ -n $target ]]; then opts+=(--cmd "tsh ssh --no-relogin --request-mode=off -tt $target @SHELLI_BASH@"); fi
if ((sudo_mode)); then
  profile_file=$(mktemp "${TMPDIR:-/tmp}/shelli-priv-profile.XXXXXXXX")
  chmod 600 "$profile_file"
  python3 - "$profile_file" "$host" "$user" "$target" <<'PY'
import json,sys
path,host,user,target=sys.argv[1:]
p={"transport":"teleport" if target else "local","expected_host":host,"expected_user":user,
   "privilege":{"ttl":"20m","idle_timeout":"8m"}}
if target: p["target"]=target
with open(path,"w") as f: json.dump({"profiles":{"fixture":p}},f)
PY
  "$bin" --profiles-file "$profile_file" create "$name" --profile fixture
else
  "$bin" create "$name" "${opts[@]}"
fi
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
  # PTY output uses CRLF; command substitution removes LF but not CR.
  # Normalize terminal output for scalar assertions, not in the execution API.
  actual_uid=$("$bin" exec "$name" --shell --strip-ansi 'id -u') || fail "root identity command failed"
  [[ $actual_uid == 0 ]] || fail "expected root UID 0, got $(printf '%q' "$actual_uid")"
  "$bin" context "$name" --json | python3 -c 'import sys,json,datetime as dt; r=json.load(sys.stdin); f=r["stack"][-1]; assert f["idle_seconds"]==480; assert 1170 < (dt.datetime.fromisoformat(f["expires_at"].replace("Z","+00:00"))-dt.datetime.now(dt.timezone.utc)).total_seconds() <= 1201'
  echo "PASS: root identity and profile privilege defaults verified (MFA occurrence is not inferred)"
  source "$root/tests/task-control.bash"
  check_task_control "$name"
  source "$root/tests/machine-payload.bash"
  check_machine_payload "$name"
  source "$root/tests/filesystem.bash"
  check_filesystem "$name"
  if [[ ${SHELLI_TEST_FS_WRITE:-0} == 1 ]]; then
    source "$root/tests/filesystem-write.bash"
    check_filesystem_write "$name"
  fi
fi
parent=$("$bin" context "$name")
if [[ -n $container ]]; then
  [[ $container =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]*$ ]] || fail "invalid container name"
  expected=$("$bin" exec "$name" --shell --strip-ansi "command docker exec $container hostname") || fail "Docker hostname probe failed"
  "$bin" enter "$name" --docker "$container"
  actual_host=$("$bin" exec "$name" --shell --strip-ansi hostname) || fail "container hostname command failed"
  [[ -n $expected && $actual_host == "$expected" ]] || fail "expected container hostname $(printf '%q' "$expected"), got $(printf '%q' "$actual_host")"
  "$bin" context "$name" --tree
  source "$root/tests/task-control.bash"
  check_task_control "$name"
  source "$root/tests/machine-payload.bash"
  check_machine_payload "$name"
  source "$root/tests/filesystem.bash"
  check_filesystem "$name"
  if [[ ${SHELLI_TEST_FS_WRITE:-0} == 1 ]]; then
    source "$root/tests/filesystem-write.bash"
    check_filesystem_write "$name"
  fi
  "$bin" leave "$name"
  [[ $("$bin" context "$name") == "$parent" ]] || fail "wrong Docker parent restored"
  echo "PASS: Docker entry and exact parent restoration"
  # Separate disposable exec shells; no container restart or state change.
  "$bin" enter "$name" --docker "$container" --ttl 3s --idle-timeout 30s
  sleep 4
  status=$("$bin" context "$name" --json)
  [[ $status == *'"state": "expired"'* && $status == *'privilege_lifetime_expired'* ]] || fail "lifetime expiry not reported: $status"
  expect_fail "$bin" exec "$name" --shell 'printf MUST_NOT_RUN'
  expect_fail "$bin" enter "$name" --shell
  "$bin" leave "$name"
  [[ $("$bin" context "$name") == "$parent" ]] || fail "expired context did not leave to parent"
  echo "PASS: explicit lifetime override denies execution without switching context"
  "$bin" enter "$name" --docker "$container" --ttl 30s --idle-timeout 2s
  sleep 3
  status=$("$bin" context "$name" --json)
  [[ $status == *'"state": "expired"'* && $status == *'privilege_idle_expired'* ]] || fail "idle expiry not reported: $status"
  expect_fail "$bin" exec "$name" --shell 'printf MUST_NOT_RUN'
  "$bin" leave "$name"
  [[ $("$bin" context "$name") == "$parent" ]] || fail "idle-expired context did not leave to parent"
  echo "PASS: idle expiry and verified leave"
fi
if ((sudo_mode)); then
  "$bin" leave "$name"
  [[ $("$bin" context "$name") == "$initial" ]] || fail "wrong sudo parent restored"
  actual_user=$("$bin" exec "$name" --shell --strip-ansi 'id -un') || fail "parent identity command failed"
  [[ $actual_user == "$user" ]] || fail "expected parent user $(printf '%q' "$user"), got $(printf '%q' "$actual_user")"
  echo "PASS: sudo parent restored"
fi
# Only exit a disposable nested Bash, never the container or remote service.
"$bin" enter "$name" --shell
"$bin" exec "$name" --shell 'TMOUT=1'
sleep 3
status=$("$bin" context "$name" --json)
[[ $status == *'"state": "uncertain"'* && $status == *'child_exited'* ]] || fail "idle child exit not detected: $status"
set +e
out=$("$bin" exec "$name" --shell --json 'printf MUST_NOT_RUN' 2>&1)
rc=$?
set -e
[[ $rc == 125 && $out == *'"guard_rejected": true'* && $out != *MUST_NOT_RUN* ]] || fail "unexpected child exit not rejected: $out"
[[ $("$bin" context "$name" --json) == *'"state": "uncertain"'* ]] || fail "missing quarantine"
expect_fail "$bin" leave "$name"
echo "PASS: unexpected child exit cannot fall through"
expect_fail "$bin" context "$name" --recover --expect-context invalid
"$bin" context "$name" --recover --expect-context "$initial" --json
[[ $("$bin" context "$name") == "$initial" ]] || fail "wrong recovered parent"
[[ $("$bin" exec "$name" --shell 'printf recovered') == recovered ]] || fail "recovered parent cannot execute"
echo "PASS: explicit recovery of saved parent"
echo "All managed-transition integration tests passed."
