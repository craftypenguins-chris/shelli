# Shared private machine-protocol regression; no remote file writes.
check_machine_payload() {
  local session=$1 original before after result size
  original=$("$bin" context "$session")
  # A successful warm-up waits for the exact prompt and establishes a
  # stable history boundary before checking complete suppression.
  "$bin" machine probe "$session" --size 0 --expect-context "$original"
  before=$("$bin" read "$session" --all --json)
  for size in 1 256 65536; do
    result=$("$bin" machine probe "$session" --size "$size" --json --expect-context "$original")
    # Independently verify the byte count, digest and fixture bytes.
    printf '%s' "$result" | python3 -c '
import sys,json,hashlib,base64
r=json.load(sys.stdin)
n=int(sys.argv[1])
d=base64.b64decode(r["data_base64"],validate=True)
prefix=b"shelli-private-fixture:\x00\r\n\xff\x80\x1b\x1e\x1f"
assert len(d)==r["size"]==n
assert d==prefix[:n]+bytes(max(0,n-len(prefix)))
assert hashlib.sha256(d).hexdigest()==r["sha256"]
assert r["context_generation"]>=1
' "$size" || fail "binary payload verification failed"
  done
  local fixture
  fixture=$(mktemp "${TMPDIR:-/tmp}/shelli-upload-probe.XXXXXXXX")
  python3 - "$fixture" <<'PY'
import sys
with open(sys.argv[1],"wb") as f:
    f.write(bytes(range(256))*16)
PY
  result=$("$bin" machine upload-probe "$session" --from "$fixture" --expect-context "$original" --json) || { rm -f -- "$fixture"; fail "upload probe failed"; }
  printf '%s' "$result" | python3 -c 'import sys,json,hashlib; r=json.load(sys.stdin); assert r["size"]==4096 and r["sha256"]==hashlib.sha256(bytes(range(256))*16).hexdigest(); assert not r["data_base64"]' || { rm -f -- "$fixture"; fail "upload probe integrity failed"; }
  expect_fail "$bin" machine upload-probe "$session" --from "$fixture" --expect-context wrong
  rm -f -- "$fixture"
  after=$("$bin" read "$session" --all --json)
  [[ $before == "$after" ]] || fail "private machine traffic changed terminal history"
  expect_fail "$bin" machine probe "$session" --size 65537
  expect_fail "$bin" machine probe "$session" --expect-context wrong
  [[ $("$bin" context "$session") == "$original" ]] || fail "machine operation changed context"
  [[ $("$bin" exec "$session" --shell 'printf healthy') == healthy ]] || fail "normal execution after machine probe failed"
  echo "PASS: private binary payload, checksum, limits and unchanged local history ($session)"
}
