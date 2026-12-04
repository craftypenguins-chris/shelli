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
profile_file=
cleanup() {
  local rc=$?
  trap - EXIT
  if [[ -n $profile_file ]]; then rm -f -- "$profile_file"; fi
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
# Replacement must be explicit, instance-pinned, and never overwrite a
# live session. The old transcript is archived before any replacement.
old_instance=$("$bin" context "$b" --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["instance_id"])')
replace_opts=(--guarded --replace-stopped --expect-instance "$old_instance" --expect-host "$host" --expect-user "$user")
if [[ -n $target ]]; then replace_opts+=(--cmd "tsh ssh --no-relogin --request-mode=off -tt $target @SHELLI_BASH@"); fi
expect_fail "$bin" create "$b" "${replace_opts[@]}"
expect_fail "$bin" stop "$b" --expect-instance wrong
expect_fail "$bin" kill "$b" --expect-instance wrong
"$bin" stop "$b" --expect-instance "$old_instance"
deadline=$((SECONDS+15))
while ((SECONDS<deadline)); do
  status=$("$bin" context "$b" --json)
  [[ $status == *'"state": "stopped"'* && $status != *'"launcher_cleanup_pending": true'* ]] && break
  sleep 0.1
done
[[ $status == *'"state": "stopped"'* && $status != *'"launcher_cleanup_pending": true'* ]] || fail "launcher not reaped"
# Read the exact old history before replacement, without modifying the cursor.
old_history=$("$bin" read "$b" --all --json)
expect_fail "$bin" create "$b" --guarded --replace-stopped --expect-instance wrong --expect-host "$host" --expect-user "$user"
# Profile configuration is local to the test runtime, never the user's
# actual config. Replace using the same target but a fresh profile snapshot.
profile_file=$(mktemp "${TMPDIR:-/tmp}/shelli-profile.XXXXXXXX")
chmod 600 "$profile_file"
python3 - "$profile_file" "$host" "$user" "$target" <<'PY'
import json,sys
path,host,user,target=sys.argv[1:]
p={"transport":"teleport" if target else "local","expected_host":host,
   "expected_user":user,"ready_timeout":120,"execution_timeout":37,
   "privilege":{"ttl":"2m","idle_timeout":"30s"}}
if target: p["target"]=target
with open(path,"w") as f: json.dump({"profiles":{"fixture":p}},f)
PY
"$bin" --profiles-file "$profile_file" profile list --json | python3 -c 'import sys,json; r=json.load(sys.stdin); assert len(r)==1 and r[0]["name"]=="fixture"'
"$bin" --profiles-file "$profile_file" profile show fixture --json | python3 -c 'import sys,json; r=json.load(sys.stdin); assert r["execution_timeout"]==37 and r["privilege_ttl_seconds"]==120'
expect_fail "$bin" --profiles-file "$profile_file" create "$b" --profile fixture --cmd false
replacement=$("$bin" --profiles-file "$profile_file" create "$b" --profile fixture --replace-stopped --expect-instance "$old_instance" --json)
rm -f -- "$profile_file"
profile_file=
archive=$(printf '%s' "$replacement" | python3 -c 'import sys,json; print(json.load(sys.stdin)["archive_path"])')
[[ -d $archive ]] || fail "archive missing"
# JSON transcript is UTF-8 normalized by Go; compare the known ASCII fixture
# and the complete stored metadata identity rather than printing history.
printf '%s' "$old_history" | python3 -c '
import json,os,stat,sys
p,instance=sys.argv[1:]
assert stat.S_IMODE(os.stat(p).st_mode)==0o700
for n in ("session.meta","session.out"):
    assert stat.S_IMODE(os.stat(os.path.join(p,n)).st_mode)==0o600
with open(os.path.join(p,"session.meta")) as f:
    m=json.load(f)
assert m["instance_id"]==instance and m["state"]=="stopped"
with open(os.path.join(p,"session.out"),"rb") as f:
    raw=f.read()
assert raw.decode("utf-8",errors="replace")==json.load(sys.stdin)["output"]
' "$archive" "$old_instance" || fail "archive verification failed"
new_status=$("$bin" context "$b" --wait-ready --bind --timeout 90 --json)
new_instance=$(printf '%s' "$new_status" | python3 -c 'import sys,json; print(json.load(sys.stdin)["instance_id"])')
[[ $new_instance != "$old_instance" ]] || fail "replacement reused instance"
expect_fail "$bin" stop "$b" --expect-instance "$old_instance"
expect_fail "$bin" kill "$b" --expect-instance "$old_instance"
expect_fail "$bin" exec "$b" --shell --expect-context "$tb" 'printf MUST_NOT_RUN'
[[ $("$bin" exec "$b" --shell 'printf healthy') == healthy ]] || fail "replacement not healthy"
printf '%s' "$new_status" | python3 -c 'import sys,json; r=json.load(sys.stdin); assert r["profile"]["name"]=="fixture" and r["profile"]["execution_timeout"]==37'
task=$("$bin" exec "$b" --shell --detach 'printf profile-default')
"$bin" task status "$task" --json | python3 -c 'import sys,json; r=json.load(sys.stdin); assert r["timeout_seconds"]==37, "unexpected task timeout: %r" % r["timeout_seconds"]'
"$bin" task wait "$task"
echo "PASS: profile replacement, private archive, independent identity and default timeout"
echo "All managed-context integration tests passed."
