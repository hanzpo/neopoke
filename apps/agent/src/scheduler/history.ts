import type { ScheduleRun } from "./store.ts";

const OUTPUT_PER_RUN = 2_000;
const HISTORY_TOTAL = 12_000;

/** Render recent runs with bounded captured stdout/stderr, newest first. */
export function formatScheduleHistory(runs: ScheduleRun[]): string {
  if (!runs.length) return "no runs";
  let result = "";
  for (const run of runs) {
    const header = `#${run.id} [${run.status}] ${run.scheduled_for}${run.error ? ` — ${run.error}` : ""}`;
    const raw = run.output?.trim();
    const captured = raw ? raw.slice(-OUTPUT_PER_RUN) : "";
    const block = `${result ? "\n" : ""}${header}${captured ? `\noutput (stdout/stderr):\n${captured}` : ""}`;
    if (result.length + block.length > HISTORY_TOTAL) {
      const remaining = HISTORY_TOTAL - result.length;
      if (remaining > 40) result += `${block.slice(0, remaining - 14)}\n…[truncated]`;
      break;
    }
    result += block;
  }
  return result;
}
