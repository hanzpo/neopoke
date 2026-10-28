import type { AgentLimits, Usage, Window } from "./api.ts";
import { ago } from "./ui.tsx";

const span = (min?: number) => {
  if (!min) return "";
  const named: Record<number, string> = { 300: "5 hours", 1440: "day", 10080: "week", 43200: "month" };
  if (named[min]) return named[min];
  return min % 1440 === 0 ? `${min / 1440} days` : `${Math.round(min / 60)} hours`;
};

const windows = (l: AgentLimits) =>
  Object.values(l)
    .filter((w): w is Window => typeof w === "object" && w !== null && "used_percentage" in w)
    .sort((a, b) => (a.window_minutes ?? 0) - (b.window_minutes ?? 0));

export function UsageCard({ usage, names = {} }: { usage: Usage | null; names?: Record<string, string> }) {
  const fmt = (ms: number) => new Date(ms).toLocaleString([], { weekday: "short", hour: "numeric", minute: "2-digit" });
  const meter = (label: string, pct?: number, resetsMs?: number) =>
    pct !== undefined && (
      <div className="meter" key={label} title={resetsMs ? `Resets ${fmt(resetsMs)}` : undefined}>
        <div className="meter-row">
          <span>{label}</span>
          <span className="meter-num">{Math.round(pct)}%</span>
        </div>
        <div className="meter-track">
          <div className={`meter-fill ${pct >= 80 ? "hot" : ""}`} style={{ width: `${Math.min(100, pct)}%` }} />
        </div>
      </div>
    );
  const agents = Object.entries(usage ?? {})
    .filter(([id, l]) => id !== "go" && l)
    .map(([id, l]) => ({ name: names[id] ?? id, limits: l as AgentLimits }));
  const g = usage?.go;
  return (
    <div className="usage-card">
      <div className="usage-title">Usage</div>
      {agents.length ? (
        agents.flatMap(({ name, limits }) =>
          windows(limits).map((w) => meter(`${name} · ${span(w.window_minutes)}`, w.used_percentage, w.resets_at * 1000)),
        )
      ) : (
        <div className="usage-none">Agent limits show up once a session reports them.</div>
      )}
      {g && (
        <>
          {meter("OpenCode Go · 5 hours", g.rolling?.percent, g.rolling && Date.parse(g.rolling.resetsAt))}
          {meter("OpenCode Go · week", g.weekly?.percent, g.weekly && Date.parse(g.weekly.resetsAt))}
          {meter("OpenCode Go · month", g.monthly?.percent, g.monthly && Date.parse(g.monthly.resetsAt))}
        </>
      )}
      {agents.some((a) => a.limits.at) && (
        <div className="usage-none">
          {agents
            .filter((a) => a.limits.at)
            .map((a) => `${a.name} as of ${ago(a.limits.at as string).toLowerCase()}`)
            .join(" · ")}
        </div>
      )}
    </div>
  );
}
