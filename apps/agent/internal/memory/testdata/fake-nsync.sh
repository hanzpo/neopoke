#!/bin/sh
case "$1" in
merge)
  python3 - "$2" "$3" "$4" <<'PY'
import json, subprocess, sys
base, ours, theirs = sys.argv[1:4]
r = subprocess.run(["git", "merge-file", "-p", "--union", ours, base, theirs], capture_output=True, text=True)
print(json.dumps({"text": r.stdout, "lost": []}))
PY
  ;;
*) echo "unknown $1" >&2; exit 2 ;;
esac
