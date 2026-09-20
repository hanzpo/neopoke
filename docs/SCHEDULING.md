# Scheduling

Neo stores schedules and run history in the existing `neopoke.db`. Ask Neo to use its `schedules` tool to add/list/enable/disable/remove/run/history jobs. Changes persist across restarts.

Jobs use standard five-field cron (`minute hour day month weekday`) and an explicit IANA timezone. Lists, ranges, steps, month/day names, and Sunday as 0 or 7 are supported. When both day fields are restricted, traditional cron OR semantics apply.

Examples:

- Agent: `0 9 * * mon-fri`, `America/Toronto`, kind `agent`, payload `{ "goal": "Review the workspace TODOs and report priorities" }`.
- Script: `*/15 * * * *`, `UTC`, kind `script`, payload `{ "path": "health-check", "args": ["--quiet"] }`.

Scripts are never passed through a shell. They must be executable regular targets whose resolved path is inside `NEOPOKE_SCRIPTS_DIR` (default `~/.neopoke/scripts`); arguments are passed directly. Runtime is capped (default 1800 seconds, maximum 86400), output is retained up to 50 KB, and the environment is intentionally minimal. Create and review approved scripts in that directory separately.

Overlap is denied by default per job. Set `allowOverlap` only deliberately. Agent jobs reuse the normal worker queue and global concurrency cap. Every occurrence is deduplicated by its UTC minute. Run history records status, output/error, exit code, and worker task id. Failed scripts are reported into the schedule's originating Matrix room; worker failures use normal task reporting.

The scheduler starts with the daemon. Deploy/restart the daemon after installing this version; no system cron or privileged installation is needed.
