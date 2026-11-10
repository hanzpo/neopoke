#!/bin/sh
echo "$@" >> "${NSYNC_ARGS:-/dev/null}"
case "$1" in
merge)
  python3 - "$2" "$3" "$4" <<'PY'
import json,sys
base,ours,theirs=[open(p).read() for p in sys.argv[1:4]]
b=base.splitlines(); o=ours.splitlines(); t=theirs.splitlines()
out=[]
for i in range(max(len(o),len(t))):
    bo=b[i] if i<len(b) else None
    oo=o[i] if i<len(o) else None
    tt=t[i] if i<len(t) else None
    out.append(oo if oo!=bo else tt)
print(json.dumps({"text":"\n".join(x for x in out if x is not None)+"\n","lost":[]}))
PY
  ;;
tasks)
  case "$*" in *--done*) printf '[{"path":"to do.md","line":9,"id":null,"text":"old thing","done":true,"fields":{},"heading":["To do","later"],"indent":0}]'; exit 0 ;; esac
  printf '[{"path":"to do.md","line":3,"id":"a1b2","text":"write the essay","done":false,"fields":{"due":"2026-11-12"},"heading":["To do","now"],"indent":0},{"path":"other.md","line":1,"text":"elsewhere","done":false,"fields":{},"heading":[],"indent":0}]'
  ;;
edit|add)
  printf '{"path":"to do.md","line":3,"id":"a1b2","text":"write the essay","done":true,"fields":{},"heading":["To do","now"],"indent":0}'
  ;;
*) echo "unknown $1" >&2; exit 2 ;;
esac
