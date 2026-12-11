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
  # Raw mode is an explicit experimental gate; this suite owns disposable
  # sessions. Do not run it automatically against a production shell.
  expect_fail "$bin" machine raw-probe "$session" --size 0
  expect_fail "$bin" machine raw-probe "$session" --disposable --size 65537
  expect_fail "$bin" machine raw-probe "$session" --disposable --expect-context wrong
  for size in 0 256 65536; do
    result=$("$bin" machine raw-probe "$session" --disposable --size "$size" --json --expect-context "$original") || fail "raw PTY diagnostic failed at size $size"
    printf '%s' "$result" | python3 -c '
import sys,json,hashlib
r=json.load(sys.stdin)
n=int(sys.argv[1])
assert r["size"]==n and r["backend"]=="raw-pty-v1" and r["terminal_restored"]
assert r["sha256"]==hashlib.sha256((bytes(range(256))*256)[:n]).hexdigest()
assert not r["data_base64"]
' "$size" || fail "raw PTY receipt invalid"
  done
  fixture=$(mktemp "${TMPDIR:-/tmp}/shelli-stream-probe.XXXXXXXX")
  python3 - "$fixture" <<'PY'
import sys
d=bytearray(bytes(range(256))*1024)
d[:8]=b"\x1e"*8
d[8:16]=b"\r\n\x10\x11\x00\xff\x1b\x7f"
with open(sys.argv[1],"wb") as f:
    f.write(d)
PY
  result=$("$bin" machine stream-probe "$session" --disposable --from "$fixture" --json --expect-context "$original") || { rm -f -- "$fixture"; fail "armored stream probe failed"; }
  printf '%s' "$result" | python3 -c '
import sys,json,hashlib
r=json.load(sys.stdin)
with open(sys.argv[1],"rb") as f: d=f.read()
assert r["size"]==len(d)==262144 and r["backend"]=="armored-pty-v2" and r["terminal_restored"]
assert r["sha256"]==hashlib.sha256(d).hexdigest()
assert not r["data_base64"]
' "$fixture" || { rm -f -- "$fixture"; fail "armored stream receipt invalid"; }
  result=$("$bin" machine stream-probe "$session" --disposable --from "$fixture" --operation hash --json --expect-context "$original") || { rm -f -- "$fixture"; fail "hash-only stream failed"; }
  printf '%s' "$result" | python3 -c '
import sys,json,hashlib
r=json.load(sys.stdin)
with open(sys.argv[1],"rb") as f: d=f.read()
assert r["operation"]=="hash" and not r.get("cancelled",False) and r["terminal_restored"]
assert r["size"]==len(d) and r["sha256"]==hashlib.sha256(d).hexdigest()
assert not r["data_base64"]
' "$fixture" || { rm -f -- "$fixture"; fail "hash-only receipt invalid"; }
  result=$("$bin" machine stream-probe "$session" --disposable --from "$fixture" --operation hash --cancel-after 1 --json --expect-context "$original") || { rm -f -- "$fixture"; fail "packet-boundary cancellation failed"; }
  printf '%s' "$result" | python3 -c '
import sys,json,hashlib
r=json.load(sys.stdin)
with open(sys.argv[1],"rb") as f: d=f.read(65536)
assert r["operation"]=="hash" and r["cancelled"] and r["terminal_restored"]
assert r["size"]==len(d)==65536 and r["sha256"]==hashlib.sha256(d).hexdigest()
assert not r["data_base64"]
' "$fixture" || { rm -f -- "$fixture"; fail "cancellation receipt invalid"; }
  # Run the probe and controller concurrently. Pin the new operation, not
  # the previous finished probe. Only metadata crosses the control socket.
  python3 - "$bin" "$session" "$fixture" "$original" <<'PYLIVE' || { rm -f -- "$fixture"; fail "live stream cancellation failed"; }
import sys,subprocess,time,json,hashlib
binary,session,fixture,token=sys.argv[1:]
def status():
    return json.loads(subprocess.check_output([binary,"machine","stream-status",session,"--json"],timeout=5))
previous=status()
assert previous["state"]=="cancelled" and previous["acknowledged_bytes"]==65536
p=subprocess.Popen([binary,"machine","stream-probe",session,"--disposable","--from",fixture,"--operation","hash","--json","--expect-context",token],stdout=subprocess.PIPE,stderr=subprocess.PIPE)
try:
    deadline=time.monotonic()+8
    while time.monotonic()<deadline:
        st=status()
        if st["operation_id"]!=previous["operation_id"] and st["state"] in ("starting","transferring"):
            break
        if p.poll() is not None:
            raise AssertionError("probe finished before live cancellation")
        time.sleep(.01)
    else:
        raise AssertionError("active operation unavailable")
    cancel=[binary,"machine","stream-cancel",session,st["operation_id"],"--expect-instance",st["instance_id"],"--expect-generation",str(st["context_generation"]),"--json"]
    receipt=json.loads(subprocess.check_output(cancel,timeout=5))
    assert receipt["cancel_requested"] and receipt["operation_id"]==st["operation_id"]
    out,err=p.communicate(timeout=35)
    assert p.returncode==0,err.decode(errors="replace")
    r=json.loads(out)
    final=status()
    assert final["operation_id"]==r["operation_id"]==st["operation_id"]
    assert final["state"]=="cancelled" and final["cancel_requested"] and final["terminal_restored"]
    assert not final["launcher_stop_requested"] and final["finished_at"]
    assert r["live_cancelled"] and r["cancelled"] and r["terminal_restored"]
    assert receipt["acknowledged_bytes"]<=r["size"]<=262144
    assert final["acknowledged_bytes"]==r["size"] and r["size"]%65536==0
    assert r["size"]-receipt["acknowledged_bytes"]<=65536
    with open(fixture,"rb") as f: d=f.read(r["size"])
    assert hashlib.sha256(d).hexdigest()==r["sha256"]
    assert subprocess.run(cancel,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,timeout=5).returncode!=0
finally:
    if p.poll() is None:
        # The daemon owns the operation and its finite deadline. Do not
        # inject terminal input or attempt an unsafe recovery.
        p.kill()
        p.communicate()
PYLIVE
  expect_fail "$bin" machine stream-probe "$session" --disposable --from "$fixture" --operation exec
  expect_fail "$bin" machine stream-probe "$session" --disposable --from "$fixture" --cancel-after 5
  expect_fail "$bin" machine stream-probe "$session" --from "$fixture"
  expect_fail "$bin" machine stream-probe "$session" --disposable --from "$fixture" --expect-context wrong
  rm -f -- "$fixture"
  after=$("$bin" read "$session" --all --json)
  [[ $before == "$after" ]] || fail "private machine traffic changed terminal history"
  expect_fail "$bin" machine probe "$session" --size 65537
  expect_fail "$bin" machine probe "$session" --expect-context wrong
  [[ $("$bin" context "$session") == "$original" ]] || fail "machine operation changed context"
  [[ $("$bin" exec "$session" --shell 'printf healthy') == healthy ]] || fail "normal execution after machine probe failed"
  echo "PASS: private binary payload, raw PTY, armored echo/hash/planned/live cancel, terminal restoration and unchanged local history ($session)"
}
