#!/bin/sh
# Fake `pi -p`: records its argv (one per line) in $FAKEPI_ARGS, then behaves per $FAKEPI_MODE.
: > "$FAKEPI_ARGS"
for a in "$@"; do printf '%s\n---\n' "$a" >> "$FAKEPI_ARGS"; done
case "$FAKEPI_MODE" in
  json) echo 'Sure! {"a": {"b": 1}} hope that helps' ;;
  fail) echo "boom: no model" >&2; exit 3 ;;
  silent) exit 4 ;;
  hang) exec sleep 5 ;;
  *) echo "  hello there  " ;;
esac
