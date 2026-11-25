#!/bin/sh
# Status line for durable tasks' Claude Code sessions. Shows the task and model, and
# reports Claude's rate-limit usage (only Claude Code sees it) to the daemon at most
# once a minute, for the agents board.
# Called from --settings as: claude-statusline.sh <daemon-url> <task-id> <hook-token>
input=$(cat)
case "$input" in
  *\"rate_limits\"*\"used_percentage\"*|*\"used_percentage\"*\"rate_limits\"*)
    stamp="/tmp/neopoke-usage-$2"
    now=$(date +%s)
    last=$(cat "$stamp" 2>/dev/null || echo 0)
    if [ $((now - last)) -ge 60 ]; then
      (
        if printf '%s' "$input" | curl -fsS -m 5 -o /dev/null -X POST \
          -H content-type:application/json \
          -H "x-neopoke-hook: $3" \
          --data-binary @- "$1/durable/$2/usage" 2>/dev/null; then
          printf '%s\n' "$now" >"$stamp"
        fi
      ) </dev/null >/dev/null 2>&1 &
    fi
    ;;
esac
model=$(printf '%s' "$input" | sed -n 's/.*"display_name" *: *"\([^"]*\)".*/\1/p' | head -n 1)
printf 'neo task #%s%s\n' "$2" "${model:+ · $model}"
