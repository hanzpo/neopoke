import type { AgentLimits, Usage, Window } from "./api.ts";
import { ago } from "./ui.tsx";

const span = (min?: number) => {
  if (!min) return "";
  const named: Record<number, string> = { 300: "5 hours", 1440: "day", 10080: "week", 43200: "month" };
  if (named[min]) return named[min];
  return min % 1440 === 0 ? `${min / 1440} days` : `${Math.round(min / 60)} hours`;
};

const KNOWN: Record<string, string> = { claude: "Claude", codex: "Codex", opencode: "OpenCode" };

const windows = (l: AgentLimits) =>
  Object.values(l)
    .filter((w): w is Window => typeof w === "object" && w !== null && "used_percentage" in w)
    .sort((a, b) => (a.window_minutes ?? 0) - (b.window_minutes ?? 0));

/** A reading older than this shows dimmed, with its age on hover. */
const STALE = 6 * 3600_000;
/** An agent with no reading for this long isn't in use; only the default one still shows. */
const IDLE = 3 * 86400_000;

type Row = { label: string; pct: number | null; resets?: number; at?: string };

/** Each agent's rate-limit windows, for the agents in use. A window that has reset since
 *  its last reading shows no number, since the old one no longer says anything. */
export function UsageCard({ usage, names = {}, main }: { usage: Usage | null; names?: Record<string, string>; main?: string }) {
  const now = Date.now();
  const fmt = (ms: number) => new Date(ms).toLocaleString([], { weekday: "short", hour: "numeric", minute: "2-digit" });
  const rows: Row[] = [];
  for (const [id, l] of Object.entries(usage ?? {})) {
    if (id === "go" || !l) continue;
    const limits = l as AgentLimits;
    const at = limits.at as string | undefined;
    if (id !== main && (!at || now - Date.parse(at) > IDLE)) continue;
    for (const w of windows(limits)) {
      const resets = w.resets_at * 1000;
      const reset = !!resets && resets < now;
      rows.push({ label: `${names[id] ?? KNOWN[id] ?? id} · ${span(w.window_minutes)}`, pct: reset ? null : w.used_percentage, resets, at });
    }
  }
  const g = usage?.go;
  for (const [label, w] of [
    ["OpenCode Go · 5 hours", g?.rolling],
    ["OpenCode Go · week", g?.weekly],
    ["OpenCode Go · month", g?.monthly],
  ] as const) {
    if (!w) continue;
    const resets = Date.parse(w.resetsAt);
    if (resets && resets < now) continue;
    rows.push({ label, pct: w.percent, resets });
  }
  if (!rows.length) return null;
  return (
    <div className="usage-card">
      <div className="usage-title">Usage</div>
      {rows.map((r) => {
        const stale = r.pct === null || (!!r.at && now - Date.parse(r.at) > STALE);
        const title =
          r.pct === null
            ? `Reset ${r.resets ? fmt(r.resets) : ""}; no reading since. It updates while a task runs.`
            : [r.at && `As of ${ago(r.at).toLowerCase()}`, r.resets && `Resets ${fmt(r.resets)}`].filter(Boolean).join(" · ");
        return (
          <div className={`meter ${stale ? "stale" : ""}`} key={r.label} title={title || undefined}>
            <div className="meter-row">
              <span>{r.label}</span>
              <span className="meter-num">{r.pct === null ? "–" : `${Math.round(r.pct)}%`}</span>
            </div>
            <div className="meter-track">
              <div className={`meter-fill ${(r.pct ?? 0) >= 80 ? "hot" : ""}`} style={{ width: `${Math.min(100, r.pct ?? 0)}%` }} />
            </div>
          </div>
        );
      })}
    </div>
  );
}
