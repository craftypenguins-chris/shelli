# Read-only filesystem regression. All writes are fixture creation through
# ordinary guarded exec, not filesystem APIs. Cleanup stays pinned to the
# verified source context and refuses to guess if that context is lost.
check_filesystem_backend() (
  local backend=$2
  local session=$1 token remote_dir="" local_dir="" before after meta version
  token=$("$bin" context "$session")
  cleanup_fs() {
    local rc=$?
    trap - EXIT
    if [[ -n $remote_dir ]]; then
      if ! "$bin" exec "$session" --shell --expect-context "$token" "rm -rf -- '$remote_dir'" >/dev/null; then
        echo "Fixture cleanup failed; inspect original context and path $remote_dir" >&2
        rc=1
      fi
    fi
    if [[ -n $local_dir ]]; then rm -rf -- "$local_dir"; fi
    exit "$rc"
  }
  trap cleanup_fs EXIT
  "$bin" fs capabilities "$session" --backend "$backend" --expect-context "$token" --json | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["backend"]==sys.argv[1] and r["max_read_bytes"]==61440' "$backend"
  remote_dir=$("$bin" exec "$session" --shell --expect-context "$token" 'mktemp -d /tmp/shelli-fs.XXXXXXXX')
  [[ $remote_dir =~ ^/tmp/shelli-fs\.[a-zA-Z0-9]{8}$ ]] || { remote_dir=""; fail "unexpected fixture directory"; }
  local_dir=$(mktemp -d "${TMPDIR:-/tmp}/shelli-download.XXXXXXXX")
  "$bin" exec "$session" --shell --expect-context "$token" "printf '\\000\\377\\015\\012\\033\\036\\037PRIVATE-FS' > '$remote_dir/binary'; head -c 70000 /dev/zero >> '$remote_dir/binary'; touch '$remote_dir/empty'; ln -s binary '$remote_dir/link'; mkfifo '$remote_dir/pipe'; touch '$remote_dir/sp ace'" >/dev/null
  # Warm up the private channel after the fixture setup prompt.
  meta=$("$bin" fs stat "$session" --backend "$backend" "$remote_dir/binary" --expect-context "$token" --json)
  version=$(printf '%s' "$meta" | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["metadata"]["type"]=="file"; print(r["metadata"]["version"])')
  if [[ $backend == armored-pty-v2 ]]; then
    "$bin" fs stat "$session" "$remote_dir/binary" --backend inline-gnu --expect-context "$token" --expect-version "$version" --json >/dev/null || fail "cross-backend metadata version mismatch"
  fi
  before=$("$bin" read "$session" --all --json)
  "$bin" fs ls "$session" --backend "$backend" "$remote_dir" --expect-context "$token" --json | python3 -c 'import json,sys,base64; r=json.load(sys.stdin); assert {base64.b64decode(e["name_base64"]):e["type"] for e in r["entries"]}=={b"binary":"file",b"empty":"file",b"link":"symlink",b"pipe":"fifo",b"sp ace":"file"}'
  "$bin" fs read "$session" --backend "$backend" "$remote_dir/binary" --length 256 --expect-version "$version" --expect-context "$token" --raw | python3 -c 'import sys; p=b"\x00\xff\r\n\x1b\x1e\x1fPRIVATE-FS"; assert sys.stdin.buffer.read()==p+bytes(256-len(p))'
  "$bin" fs read "$session" --backend "$backend" "$remote_dir/empty" --expect-context "$token" --json | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["eof"] and not r["content_base64"]'
  "$bin" fs download "$session" --backend "$backend" "$remote_dir/binary" "$local_dir/file" --expect-context "$token" --expect-version "$version" --json | python3 -c 'import json,sys,hashlib; r=json.load(sys.stdin); p=b"\x00\xff\r\n\x1b\x1e\x1fPRIVATE-FS"+bytes(70000); assert r["size"]==len(p) and r["sha256"]==hashlib.sha256(p).hexdigest()'
  python3 - "$local_dir/file" <<'PY'
import sys,os,stat
p=sys.argv[1]
assert stat.S_IMODE(os.stat(p).st_mode)==0o600
with open(p,"rb") as f:
    assert f.read()==b"\x00\xff\r\n\x1b\x1e\x1fPRIVATE-FS"+bytes(70000)
PY
  "$bin" fs download "$session" --backend "$backend" "$remote_dir/empty" "$local_dir/empty" --expect-context "$token" --json | python3 -c 'import json,sys,hashlib; r=json.load(sys.stdin); assert r["size"]==0 and r["sha256"]==hashlib.sha256(b"").hexdigest()'
  [[ -f $local_dir/empty && ! -s $local_dir/empty ]] || fail "empty download mismatch"
  expect_fail "$bin" fs download "$session" --backend "$backend" "$remote_dir/binary" "$local_dir/file" --expect-context "$token"
  expect_fail "$bin" fs read "$session" --backend "$backend" "$remote_dir/link" --expect-context "$token"
  expect_fail "$bin" fs read "$session" --backend "$backend" "$remote_dir/pipe" --expect-context "$token"
  expect_fail "$bin" fs read "$session" --backend "$backend" /proc/self/status --expect-context "$token"
  expect_fail "$bin" fs read "$session" --backend "$backend" "$remote_dir/binary" --expect-context wrong
  after=$("$bin" read "$session" --all --json)
  [[ $before == "$after" ]] || fail "private filesystem traffic changed ordinary history"
  "$bin" exec "$session" --shell --expect-context "$token" "printf changed > '$remote_dir/binary'" >/dev/null
  expect_fail "$bin" fs read "$session" --backend "$backend" "$remote_dir/binary" --expect-context "$token" --expect-version "$version"
  expect_fail "$bin" fs download "$session" --backend "$backend" "$remote_dir/binary" "$local_dir/stale" --expect-context "$token" --expect-version "$version"
  [[ ! -e $local_dir/stale ]] || fail "stale download published a file"
  [[ $("$bin" exec "$session" --shell --expect-context "$token" 'printf healthy') == healthy ]] || fail "execution after filesystem read failed"
  echo "PASS: read-only filesystem, binary ranges, verified download, version and transcript privacy ($session, $backend)"
)

check_filesystem() {
  check_filesystem_backend "$1" inline-gnu
  check_filesystem_backend "$1" armored-pty-v2
}
