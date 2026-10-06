import { Cloud, Eye, EyeSlash, Laptop } from "@phosphor-icons/react";
import type { CSSProperties } from "react";
import type { Status, Task, Usage } from "./api.ts";
import { ago, IconButton, isFinished, Lozenge, StatusIcon, type HiddenControls } from "./ui.tsx";
import { UsageCard } from "./UsageCard.tsx";

const COLUMNS: { key: Status; title: string; empty: string; match: (s: Status) => boolean }[] = [
  { key: "queued", title: "Queued", empty: "Nothing waiting to start.", match: (s) => s === "queued" },
  { key: "running", title: "Working", empty: "Nothing running.", match: (s) => s === "running" },
  { key: "blocked", title: "Needs you", empty: "Nothing is waiting on you.", match: (s) => s === "blocked" },
  { key: "awaiting", title: "Awaiting instructions", empty: "Nothing finished its turn.", match: (s) => s === "awaiting" },
  { key: "done", title: "Done", empty: "Nothing finished yet.", match: (s) => s === "done" || s === "failed" || s === "stopped" },
];

/** The kanban of Claude (durable) tasks, with the stat tiles above it. */
export function BoardView(p: {
  tasks: Task[];
  all: Task[];
  loaded: boolean;
  failed: boolean;
  filtered: boolean;
  open: number | null;
  onOpen: (id: number) => void;
  usage: Usage | null;
  hidden: HiddenControls;
}) {
  const { tasks, loaded, failed, filtered, open, onOpen, usage, hidden } = p;
  const count = (pred: (t: Task) => boolean) => p.all.filter(pred).length;
  const dayAgo = Date.now() - 86_400_000;
  const stats = {
    blocked: count((t) => t.status === "blocked"),
    running: count((t) => t.status === "running"),
    awaiting: count((t) => t.status === "awaiting"),
    doneToday: count((t) => t.status === "done" && !!t.finished_at && Date.parse(t.finished_at) > dayAgo),
  };
  return (
    <>
      <section className="stats">
        <Stat label="Needs you" value={stats.blocked} tone={stats.blocked ? "warn" : undefined} hint="Asked you something" />
        <Stat label="Working" value={stats.running} hint="Claude and quick jobs" />
        <Stat label="Awaiting instructions" value={stats.awaiting} hint="Finished a turn, window open" />
        <Stat label="Done today" value={stats.doneToday} hint="Last 24 hours" />
      </section>
      <section className="kanban">
        {COLUMNS.map((c) => {
          const items = tasks.filter((t) => c.match(t.status)).slice(0, c.key === "done" ? 30 : 200);
          return (
            <div key={c.key} className={`column col-${c.key}`}>
              <div className="column-head">
                <StatusIcon status={c.key} />
                <span className="column-title">{c.title}</span>
                <span className="count">{loaded ? items.length : "–"}</span>
                {c.key === "done" && loaded && (
                  <span className="column-actions">
                    {hidden.count > 0 && (
                      <IconButton
                        label={hidden.showHidden ? "Don't show hidden tasks" : `Show ${hidden.count} hidden`}
                        className="small"
                        onClick={hidden.toggle}
                      >
                        {hidden.showHidden ? <EyeSlash size={15} /> : <Eye size={15} />}
                      </IconButton>
                    )}
                    {items.some((t) => isFinished(t.status) && !t.hidden) && (
                      <IconButton label="Hide all finished" className="small" onClick={hidden.hideAll}>
                        <EyeSlash size={15} />
                      </IconButton>
                    )}
                  </span>
                )}
              </div>
              <div className="cards">
                {!loaded && !failed && <div className="card skeleton" />}
                {loaded && items.length === 0 && <p className="column-empty">{filtered ? "No matches." : c.empty}</p>}
                {items.map((t, i) => (
                  <Card key={t.id} t={t} i={i} active={t.id === open} onOpen={() => onOpen(t.id)} />
                ))}
              </div>
            </div>
          );
        })}
      </section>
      <details className="mobile-only usage-details">
        <summary>Usage</summary>
        <UsageCard usage={usage} />
      </details>
    </>
  );
}

function Stat({ label, value, hint, tone }: { label: string; value: number; hint: string; tone?: "warn" }) {
  return (
    <div className={`stat ${tone ?? ""}`}>
      <div className="stat-label">{label}</div>
      <div className="stat-value">{value}</div>
      <div className="stat-hint">{hint}</div>
    </div>
  );
}

function Card({ t, i, active, onOpen }: { t: Task; i: number; active: boolean; onOpen: () => void }) {
  const where = t.cwd?.replace(/^\/home\/ubuntu\/projects\/?/, "").replace(/^~\/projects\/?/, "") || null;
  return (
    <button
      className={`card ${active ? "active" : ""} card-${t.status} ${t.hidden ? "is-hidden" : ""}`}
      onClick={onOpen}
      // Cards rise in one after another on first render; capped so long columns don't drag.
      style={{ "--i": Math.min(i, 8) } as CSSProperties}
    >
      <div className="card-top">
        {/* Keyed by status so a change remounts the glyph and plays its pop. */}
        <StatusIcon key={t.status} status={t.status} />
        <span className="card-key">#{t.id}</span>
        {(t.status === "failed" || t.status === "stopped") && (
          <span className={`chip ${t.status === "failed" ? "chip-bad" : ""}`}>{t.status === "failed" ? "Failed" : "Stopped"}</span>
        )}
        {t.status === "done" && t.tmux && <span className="chip">Window open</span>}
        <span className="card-time">{ago(t.finished_at ?? t.started_at ?? t.created_at)}</span>
      </div>
      <p className="card-title" title={t.goal}>
        {t.title ?? t.goal}
      </p>
      {t.status === "blocked" && t.progress && (
        <div className="card-ask">
          <span>{t.progress.replace(/^waiting on Hanz: /, "")}</span>
        </div>
      )}
      {t.status === "running" && t.progress && <p className="card-sub">{t.progress}</p>}
      {t.status === "awaiting" && t.result && <p className="card-sub">{t.result}</p>}
      {t.status === "failed" && t.error && <p className="card-sub bad">{t.error}</p>}
      <div className="card-meta">
        <span className="chip">
          {t.host === "mac" ? <Laptop size={13} /> : <Cloud size={13} />}
          {t.host === "mac" ? "Mac" : "EC2"}
        </span>
        {where && <span className="chip mono">{where}</span>}
      </div>
    </button>
  );
}
