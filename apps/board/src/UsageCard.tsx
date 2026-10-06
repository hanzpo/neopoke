import type { Usage } from "./api.ts";
import { ago } from "./ui.tsx";

export function UsageCard({ usage }: { usage: Usage | null }) {
  const fmt = (ms: number) => new Date(ms).toLocaleString([], { weekday: "short", hour: "numeric", minute: "2-digit" });
  const meter = (label: string, pct?: number, resetsMs?: number) =>
    pct !== undefined && (
      <div className="meter" title={resetsMs ? `Resets ${fmt(resetsMs)}` : undefined}>
        <div className="meter-row">
          <span>{label}</span>
          <span className="meter-num">{Math.round(pct)}%</span>
        </div>
        <div className="meter-track">
          <div className={`meter-fill ${pct >= 80 ? "hot" : ""}`} style={{ width: `${Math.min(100, pct)}%` }} />
        </div>
      </div>
    );
  const c = usage?.claude;
  const g = usage?.go;
  return (
    <div className="usage-card">
      <div className="usage-title">Usage</div>
      {c ? (
        <>
          {meter("Claude · 5 hours", c.five_hour?.used_percentage, c.five_hour && c.five_hour.resets_at * 1000)}
          {meter("Claude · week", c.seven_day?.used_percentage, c.seven_day && c.seven_day.resets_at * 1000)}
        </>
      ) : (
        <div className="usage-none">Claude usage shows up once a session reports it.</div>
      )}
      {g && (
        <>
          {meter("OpenCode Go · 5 hours", g.rolling?.percent, g.rolling && Date.parse(g.rolling.resetsAt))}
          {meter("OpenCode Go · week", g.weekly?.percent, g.weekly && Date.parse(g.weekly.resetsAt))}
          {meter("OpenCode Go · month", g.monthly?.percent, g.monthly && Date.parse(g.monthly.resetsAt))}
        </>
      )}
      {c?.at && <div className="usage-none">Claude as of {ago(c.at).toLowerCase()}</div>}
    </div>
  );
}
