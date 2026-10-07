#!/bin/sh
# A stand-in for `pi -p`: prints the prompt (the last argument) as a messy title and
# saves its arguments, one per line, to $FAKE_TITLE_ARGS. FAKE_TITLE_SLEEP makes it hang.
if [ -n "$FAKE_TITLE_SLEEP" ]; then exec sleep "$FAKE_TITLE_SLEEP"; fi
for a in "$@"; do last="$a"; done
if [ -n "$FAKE_TITLE_ARGS" ]; then printf '%s\n' "$@" > "$FAKE_TITLE_ARGS"; fi
printf '\n  Title: "%s."\nmore\n' "$last"
