#!/usr/bin/env bash
# End-to-end CLI/daemon regression test; only temporary sessions are created.
set -Eeuo pipefail

usage() {
  cat <<EOF
Usage: bash tests/agent-execution.sh [--teleport HOST --expect-host FQDN --expect-user USER [--sudo] [--container NAME]]
Without options, run the local Bash integration tests.
--sudo explicitly opts into a real Duo-approved sudo Bash session.
--container opts into an interactive Bash in an existing Docker container.
Set SHELLI_BIN to override the binary (default: repository ./shelli).
The current daemon must already be running the matching build, if running.
EOF
}

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
bin=${SHELLI_BIN:-"$root/shelli"}
transport=local target= expected_host= expected_user= container= sudo_test=0
while (($#)); do
  case "$1" in
    --teleport|--expect-host|--expect-user|--container)
      (($# >= 2)) || { usage >&2; exit 2; }
      case "$1" in
        --teleport) transport=teleport; target=$2 ;;
        --expect-host) expected_host=$2 ;;
        --expect-user) expected_user=$2 ;;
        --container) container=$2 ;;
      esac
      shift 2 ;;
    --sudo) sudo_test=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; exit 2 ;;
  esac
done
fail() { printf "FAIL: %s\n" "$*" >&2; exit 1; }
pass() { printf "PASS: %s\n" "$*"; }
[[ -x $bin ]] || fail "Build Shelli first: go test ./... && go build -o shelli ."
if [[ $transport == local ]]; then
  [[ -z $target && -z $expected_host && -z $expected_user && -z $container && $sudo_test == 0 ]] || fail "Remote options require --teleport"
  expected_host=$(hostname); expected_user=$(id -un)
  launch="bash --noprofile --norc -i"
else
  [[ $target =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ && -n $expected_host && -n $expected_user ]] || fail "Specify a valid target and explicit expected host/user"
  command -v tsh >/dev/null || fail "tsh not found"
  launch="tsh ssh --no-relogin --request-mode=off -tt $target bash --noprofile --norc -i"
fi
[[ -z $container || $container =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ ]] || fail "Invalid container name"
if ((sudo_test)); then [[ $expected_user != root ]] || fail "sudo test requires a non-root initial user"; fi

session="agent-test-$$-$RANDOM-$RANDOM"
created=0
cleanup() {
  local rc=$?
  trap - EXIT
  if ((created)); then
    if ((rc != 0)); then
      printf "Test failed; last sanitized terminal lines:\n" >&2
      "$bin" read "$session" --tail 12 --strip-ansi | LC_ALL=C tr -cd "\11\12\15\40-\176" >&2 || true
      printf "\n" >&2
    fi
    "$bin" kill "$session" >/dev/null || { printf "Cleanup failed for %s\n" "$session" >&2; rc=1; }
  fi
  exit "$rc"
}
trap cleanup EXIT
trap "exit 130" INT
trap "exit 143" TERM

# New output only: never send a probe into an authentication or MFA prompt.
# The clean Bash invocation normally uses bash-VERSION$ or bash-VERSION#.
wait_prompt() {
  local label=$1 echo_required=${2:-} deadline=$((SECONDS+90)) output="" chunk=""
  printf "Waiting for %s (approve Duo on your phone if prompted)...\n" "$label"
  while ((SECONDS < deadline)); do
    chunk=$("$bin" read "$session" --cursor agent-test --strip-ansi) || fail "Could not read $label"
    output+=$chunk
    if [[ $output == *"$echo_required"* && $output =~ bash-[0-9.]+[\$\#][[:space:]]*$ ]]; then return 0; fi
    sleep 0.25
  done
  fail "No clean Bash prompt for $label; no command was sent into the prompt"
}
transition() {
  "$bin" read "$session" --cursor agent-test --strip-ansi >/dev/null
  "$bin" send "$session" "$1" >/dev/null
  wait_prompt "$2" "${1%\\n}"
}
context() { "$bin" context "$session" --timeout 15; }
guarded() {
  local token=$1; shift
  "$bin" exec "$session" --shell --timeout 30 --expect-context "$token" "$@"
}
assert_output() {
  local token=$1 cmd=$2 expected=$3 actual
  actual=$(guarded "$token" "$cmd") || fail "Command failed: $cmd"
  actual=${actual//$'\r'/}
  [[ $actual == "$expected" ]] || fail "Unexpected output for $cmd: $actual"
  pass "$cmd"
}
assert_reject() {
  local label=$1 rc=0 output
  shift
  output=$("$bin" exec "$session" --shell --timeout 30 --json "$@" 'printf SHOULD_NOT_RUN' 2>&1) || rc=$?
  [[ $rc == 125 && $output =~ \"guard_rejected\"[[:space:]]*:[[:space:]]*true && $output != *SHOULD_NOT_RUN* ]] || fail "$label: expected rejection, got $rc: $output"
  pass "$label"
}
assert_status() {
  local token=$1 cmd=$2 expected=$3 rc=0 output
  output=$(guarded "$token" "$cmd") || rc=$?
  [[ $rc == "$expected" ]] || fail "$cmd: expected $expected, got $rc ($output)"
  pass "exit status $expected"
}

printf "Creating disposable session %s\n" "$session"
"$bin" create "$session" --cmd "$launch"
created=1
wait_prompt "initial shell"
user_context=$(context) || fail "Initial context unavailable (check daemon version)"
IFS="|" read -r host user uid shell_pid boot pidns mntns <<< "$user_context"
[[ $host == "$expected_host" && $user == "$expected_user" ]] || fail "Unexpected initial identity: $host / $user"
pass "verified initial identity: $host / $user"
assert_output "$user_context" "hostname" "$expected_host"
assert_output "$user_context" "whoami" "$expected_user"
assert_reject "wrong hostname" --expect-host shelli-intentionally-invalid-host
assert_reject "wrong user" --expect-user shelli-intentionally-invalid-user
assert_reject "stale token" --expect-context "$user_context-invalid"
combined=$("$bin" exec "$session" --shell --timeout 30 --expect-host "$expected_host" --expect-user "$expected_user" --expect-context "$user_context" 'printf match') || fail "Combined guards failed"
[[ $combined == match ]] || fail "Combined guards output mismatch"
pass "all matching guards"
assert_status "$user_context" "false" 1
assert_status "$user_context" 'bash -c "exit 42"' 42
assert_output "$user_context" "cd /etc; export SHELLI_TEST=hello" ""
assert_output "$user_context" "pwd" /etc
assert_output "$user_context" 'printf "%s" "$SHELLI_TEST"' hello
assert_output "$user_context" 'shelli_test_fn() { printf "%s" function-ok; }' ""
assert_output "$user_context" shelli_test_fn function-ok
start=$SECONDS
assert_output "$user_context" 'sleep 3; printf complete' complete
((SECONDS-start >= 3)) || fail "Silent command completed too early"
pass "deterministic completion after silence"
assert_output "$user_context" 'printf "stdout\n"; printf "stderr\n" >&2' $'stdout\nstderr'

parent_context=$user_context
if ((sudo_test)); then
  transition 'sudo bash --noprofile --norc -i\n' "sudo Bash"
  root_context=$(context) || fail "Root context unavailable"
  IFS="|" read -r h u n p b pn mn <<< "$root_context"
  [[ $h == "$expected_host" && $u == root && $n == 0 && $b == "$boot" && $root_context != "$user_context" ]] || fail "Unexpected sudo identity"
  assert_reject "unprivileged token rejected as root" --expect-context "$user_context"
  assert_output "$root_context" "id -u" 0
  parent_context=$root_context
fi
if [[ -n $container ]]; then
  # Non-mutating Docker access and independent expected container identity.
  expected_container_host=$(guarded "$parent_context" "docker exec $container hostname") || fail "Docker exec unavailable"
  expected_container_host=${expected_container_host//$'\r'/}
  [[ -n $expected_container_host ]] || fail "Empty container hostname"
  transition "docker exec -it $container bash --noprofile --norc -i\n" "Docker Bash"
  container_context=$(context) || fail "Container context unavailable"
  IFS="|" read -r h u n p b pn mn <<< "$container_context"
  [[ $h == "$expected_container_host" && $container_context != "$parent_context" ]] || fail "Unexpected container identity"
  assert_reject "parent token rejected inside container" --expect-context "$parent_context"
  assert_output "$container_context" hostname "$expected_container_host"
  transition 'exit\n' "parent Bash"
  [[ $(context) == "$parent_context" ]] || fail "Parent context not restored"
  assert_output "$parent_context" hostname "$expected_host"
fi
if ((sudo_test)); then
  transition 'exit\n' "original Bash"
  [[ $(context) == "$user_context" ]] || fail "Original context not restored"
  assert_output "$user_context" whoami "$expected_user"
fi
if [[ $transport == local ]]; then
  rc=0
  output=$("$bin" exec "$session" --shell --expect-context "$user_context" --timeout 1 'sleep 3' 2>&1) || rc=$?
  [[ $rc != 0 && $output == *"completion not observed"* ]] || fail "Expected timeout: $output"
  rc=0
  output=$(guarded "$user_context" 'printf SHOULD_NOT_RUN' 2>&1) || rc=$?
  [[ $rc != 0 && $output == *"completion uncertain"* && $output != *SHOULD_NOT_RUN* ]] || fail "Uncertain session accepted execution: $output"
  pass "timeout fails closed and blocks subsequent execution"
fi
printf "\nAll integration tests passed. Removing temporary session.\n"
