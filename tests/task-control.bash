# Sourced by managed-tasks and managed-transitions; uses their isolated
# fixture, binary and fail/expect_fail helpers. No remote file changes.
check_task_control() {
  local session=$1 original task status seq rc output deadline
  original=$("$bin" context "$session")
  task=$("$bin" exec "$session" --shell --detach --interactive --timeout 30 \
    'shelli_read && printf "reply=<%s>" "$REPLY" && shelli_read && printf "empty=<%s>" "$REPLY"')
  for seq in 1 2; do
    deadline=$((SECONDS+10))
    while ((SECONDS<deadline)); do
      status=$("$bin" task status "$task" --json)
      if [[ $status == *'"input_ready": true'* && $status == *"\"input_sequence\": $seq"* ]]; then break; fi
      [[ $status == *'"state": "running"'* || $status == *'"state": "starting"'* ]] || fail "input task ended: $status"
      sleep 0.2
    done
    [[ $status == *'"input_ready": true'* && $status == *"\"input_sequence\": $seq"* ]] || fail "no input request $seq"
    expect_fail "$bin" task input "$task" wrong --sequence "$((seq+1))"
    if ((seq==1)); then
      "$bin" task input "$task" 'literal; $(printf nope) # \ text' --sequence 1
    else
      expect_fail "$bin" task input "$task" stale --sequence 1
      "$bin" task input "$task" '' --sequence 2
    fi
  done
  "$bin" task wait "$task"
  output=$("$bin" task output "$task" --raw)
  [[ $output == *'reply=<literal; $(printf nope) # \ text>'* && $output == *'empty=<>'* ]] || fail "cooperative input mismatch"
  status=$("$bin" task status "$task" --json)
  [[ $status == *'"context_verified": true'* ]] || fail "input context return not verified"
  expect_fail "$bin" task input "$task" late --sequence 2
  expect_fail "$bin" task cancel "$task"
  task=$("$bin" exec "$session" --shell --detach --timeout 40 'printf cancel-ready; sleep 30 && printf SHOULD_NOT_RUN')
  deadline=$((SECONDS+10))
  while ((SECONDS<deadline)); do
    output=$("$bin" task output "$task")
    [[ $output == *cancel-ready* ]] && break
    sleep 0.2
  done
  [[ $output == *cancel-ready* ]] || fail "cancel task never started"
  expect_fail "$bin" task input "$task" wrong --sequence 1
  "$bin" task cancel "$task" --json
  rc=0
  "$bin" task wait "$task" --timeout 15 || rc=$?
  status=$("$bin" task status "$task" --json)
  [[ $status == *'"cancel_requested": true'* && $status == *'"context_verified": true'* ]] || fail "unverified cancellation: $status"
  [[ $status == *'"state": "completed"'* || $status == *'"state": "interrupted"'* ]] || fail "unexpected cancellation result: $status (wait $rc)"
  output=$("$bin" task output "$task")
  [[ $output != *SHOULD_NOT_RUN* ]] || fail "sleep was not interrupted"
  [[ $("$bin" context "$session") == "$original" ]] || fail "context changed after cancellation"
  [[ $("$bin" exec "$session" --shell 'printf healthy') == healthy ]] || fail "session not reusable"
  expect_fail "$bin" task cancel "$task"
  echo "PASS: cooperative input, stale request rejection, task interrupt and verified shell return ($session)"
}
