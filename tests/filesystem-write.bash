# Write only to dedicated disposable directories in the exact context.
check_filesystem_write_backend() (
  local backend=$2
  local session=$1 remote_dir="" local_dir="" token before after version hash receipt
  local -a pins pin_args
  token=$("$bin" context "$session")
  expect_write_error() {
    local reason=$1 msg
    shift
    if msg=$("$@" 2>&1); then fail "write unexpectedly succeeded"; fi
    [[ $msg == *"Error: $reason"* ]] || fail "expected write error $reason, got: $msg"
  }
  cleanup_write_fixture() {
    local rc=$?
    trap - EXIT
    if [[ -n $remote_dir ]]; then
      if ! "$bin" exec "$session" --shell --expect-context "$token" "rm -rf -- '$remote_dir'" >/dev/null; then
        echo "Inspect original context and disposable write fixture $remote_dir" >&2
        rc=1
      fi
    fi
    if [[ -n $local_dir ]]; then rm -rf -- "$local_dir"; fi
    exit "$rc"
  }
  trap cleanup_write_fixture EXIT
  remote_dir=$("$bin" exec "$session" --shell --expect-context "$token" 'mktemp -d /tmp/shelli-write.XXXXXXXX')
  [[ $remote_dir =~ ^/tmp/shelli-write\.[a-zA-Z0-9]{8}$ ]] || { remote_dir=""; fail "unexpected fixture directory"; }
  local_dir=$(mktemp -d "${TMPDIR:-/tmp}/shelli-write-source.XXXXXXXX")
  python3 - "$local_dir" <<'PYTHON'
import sys,pathlib
p=pathlib.Path(sys.argv[1])
(p/"first").write_bytes(bytes(range(256))*16)
(p/"second").write_bytes(b"\x00\xff\r\nPRIVATE-WRITE\x1b\x1e\x1f"*9)
(p/"empty").write_bytes(b"")
(p/"bulk").write_bytes(bytes(range(256))*512+b"tail\x00\xff")
PYTHON
  "$bin" machine probe "$session" --size 0 >/dev/null
  mapfile -t pins < <("$bin" context "$session" --json | python3 -c 'import json,sys; r=json.load(sys.stdin); print(r["instance_id"]); print(r["generation"]); print(r["token"])')
  [[ ${#pins[@]} == 3 ]] || fail "missing context pins"
  pin_args=(--expect-instance "${pins[0]}" --expect-generation "${pins[1]}" --expect-context "${pins[2]}")
  expect_write_error "operation policy denied: filesystem_write_grant_required" "$bin" fs write "$session" --backend "$backend" "$remote_dir/file" --create --from "$local_dir/first" "${pin_args[@]}"
  "$bin" fs grant-write "$session" "${pin_args[@]}" --ttl 300
  before=$("$bin" read "$session" --all --json)
  receipt=$("$bin" fs write "$session" --backend "$backend" "$remote_dir/file" --create --from "$local_dir/first" "${pin_args[@]}" --json)
  printf '%s' "$receipt" | python3 -c 'import sys,json,hashlib; r=json.load(sys.stdin); assert r["backend"]==sys.argv[1] and r["created"] and r["size"]==4096 and r["sha256"]==hashlib.sha256(bytes(range(256))*16).hexdigest()' "$backend"
  expect_write_error CONFLICT "$bin" fs write "$session" --backend "$backend" "$remote_dir/file" --create --from "$local_dir/second" "${pin_args[@]}"
  "$bin" fs read "$session" "$remote_dir/file" --raw "${pin_args[@]}" | cmp - "$local_dir/first"
  version=$("$bin" fs stat "$session" "$remote_dir/file" --json "${pin_args[@]}" | python3 -c 'import sys,json; r=json.load(sys.stdin); assert r["metadata"]["mode"]==384; print(r["metadata"]["version"])')
  hash=$("$bin" fs checksum "$session" "$remote_dir/file" "${pin_args[@]}")
  expect_write_error CONFLICT "$bin" fs write "$session" --backend "$backend" "$remote_dir/file" --from "$local_dir/second" "${pin_args[@]}" --expect-version "$version" --expect-sha256 "$(printf '%064d' 0)"
  "$bin" fs read "$session" "$remote_dir/file" --raw "${pin_args[@]}" | cmp - "$local_dir/first"
  receipt=$("$bin" fs write "$session" --backend "$backend" "$remote_dir/file" --from "$local_dir/second" "${pin_args[@]}" --expect-version "$version" --expect-sha256 "$hash" --json)
  printf '%s' "$receipt" | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["backend"]==sys.argv[1] and not r["created"]' "$backend"
  "$bin" fs read "$session" "$remote_dir/file" --raw "${pin_args[@]}" | cmp - "$local_dir/second"
  expect_write_error CONFLICT "$bin" fs write "$session" --backend "$backend" "$remote_dir/file" --from "$local_dir/first" "${pin_args[@]}" --expect-version "$version" --expect-sha256 "$hash"
  "$bin" fs write "$session" --backend "$backend" "$remote_dir/empty" --create --from "$local_dir/empty" "${pin_args[@]}"
  "$bin" fs ls "$session" "$remote_dir" --json "${pin_args[@]}" | python3 -c 'import json,sys,base64; r=json.load(sys.stdin); assert {base64.b64decode(e["name_base64"]) for e in r["entries"]}=={b"file",b"empty"}'
  if [[ $backend == armored-pty-v2 ]]; then
    receipt=$("$bin" fs write "$session" --backend "$backend" "$remote_dir/bulk" --create --from "$local_dir/bulk" "${pin_args[@]}" --json)
    printf '%s' "$receipt" | python3 -c 'import sys,json,hashlib; r=json.load(sys.stdin); b=open(sys.argv[1],"rb").read(); assert r["created"] and r["size"]==len(b) and r["sha256"]==hashlib.sha256(b).hexdigest()' "$local_dir/bulk"
    "$bin" fs download "$session" "$remote_dir/bulk" "$local_dir/download" --backend armored-pty-v2 "${pin_args[@]}" >/dev/null
    cmp "$local_dir/download" "$local_dir/bulk"
  fi
  "$bin" fs revoke-write "$session" "${pin_args[@]}"
  expect_write_error "operation policy denied: filesystem_write_grant_required" "$bin" fs write "$session" --backend "$backend" "$remote_dir/denied" --create --from "$local_dir/first" "${pin_args[@]}"
  after=$("$bin" read "$session" --all --json)
  [[ $before == "$after" ]] || fail "private write changed terminal history"
  echo "PASS: staged create, binary upload, conflicts, conditional replacement, cleanup and privacy ($session, $backend)"
)

check_filesystem_write() {
  check_filesystem_write_backend "$1" inline-gnu
  check_filesystem_write_backend "$1" armored-pty-v2
}
