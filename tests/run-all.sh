#!/usr/bin/env bash
# The Python runner uses only the standard library.
set -euo pipefail
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
exec python3 "$root/run_all.py" "$@"
