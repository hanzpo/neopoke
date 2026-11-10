import { Eye, EyeSlash, FolderSimple, TerminalWindow } from "@phosphor-icons/react";
import { HostIcon, hostName } from "./hosts.tsx";
import type { Status, Task, Usage } from "./api.ts";
import { PRChip } from "./pr.tsx";
import { ago, IconButton, isFinished, StatusIcon, type HiddenControls } from "./ui.tsx";
import { UsageCard } from "./UsageCard.tsx";

const COLUMNS: { key: Status; title: string; match: (s: Status) => boolean }[] = [
  { key: "queued", title: "Queued", match: (s) => s === "queued" },
  { key: "running", title: "Working", match: (s) => s === "running" },
  { key: "blocked", title: "Needs you", match: (s) => s === "blocked" },
  { key: "awaiting", title: "Awaiting instructions", match: (s) => s === "awaiting" },
  { key: "done", title: "Finished", match: (s) => s === "done" || s === "failed" || s === "stopped" },
];

/** Durable tasks as a board, one column per state. */
export function BoardView(p: {
  tasks: Task[];
  loaded: boolean;
  failed: boolean;
  filtered: boolean;
  onOpen: (id: number) => void;
  usage: Usage | null;
  names: Record<string, string>;
  hidden: HiddenControls;
}) {
  const { tasks, loaded, failed, onOpen, usage, names, hidden } = p;
  return (
    <>
      <section className="kanban">
        {COLUMNS.map((c) => {
          const items = tasks.filter((t) => c.match(t.status)).slice(0, c.key === "done" ? 30 : 200);
          return (
            <div key={c.key} className={`column col-${c.key} ${loaded && !items.length ? "is-empty" : ""}`}>
              <div className="column-head">
                <StatusIcon status={c.key} />
                <span className="column-title">{c.title}</span>
                <span className="count">{loaded ? items.length : ""}</span>
                {c.key === "done" && loaded && (
                  <span className="column-actions">
                    {hidden.count > 0 && (
                      <IconButton
                        label={hidden.showHidden ? "Don't show hidden tasks" : `Show ${hidden.count} hidden`}
                        className="small"
                        onClick={hidden.toggle}
                      >
                        {hidden.showHidden ? <EyeSlash size={14} /> : <Eye size={14} />}
                      </IconButton>
                    )}
                    {items.some((t) => isFinished(t.status) && !t.hidden) && (
                      <IconButton label="Hide all finished" className="small" onClick={hidden.hideAll}>
                        <EyeSlash size={14} />
                      </IconButton>
                    )}
                  </span>
                )}
              </div>
              <div className="cards">
                {!loaded && !failed && <div className="card skeleton" />}
                {items.map((t) => (
                  <Card key={t.id} t={t} onOpen={() => onOpen(t.id)} />
                ))}
              </div>
            </div>
          );
        })}
      </section>
      <div className="mobile-only usage-mobile">
        <UsageCard usage={usage} names={names} />
      </div>
    </>
  );
}

function Card({ t, onOpen }: { t: Task; onOpen: () => void }) {
  const where = t.cwd?.replace(/^\/home\/(ubuntu|cloud)\/projects\/?/, "").replace(/^~\/projects\/?/, "") || null;
  return (
    <button className={`card ${t.hidden ? "is-hidden" : ""}`} onClick={onOpen}>
      <div className="card-top">
        <span className="card-key">#{t.id}</span>
        <span className="card-time">{ago(t.finished_at ?? t.started_at ?? t.created_at)}</span>
      </div>
      <div className="card-title-row">
        <StatusIcon status={t.status} />
        <p className="card-title" title={t.goal}>
          {t.title ?? t.goal}
        </p>
      </div>
      {t.status === "blocked" && t.progress && <p className="card-sub ask">{t.progress.replace(/^waiting on Hanz: /, "")}</p>}
      {t.status === "running" && t.progress && <p className="card-sub">{t.progress}</p>}
      {t.status === "awaiting" && t.result && <p className="card-sub">{t.result}</p>}
      {t.status === "failed" && t.error && <p className="card-sub bad">{t.error}</p>}
      <div className="card-meta">
        <span className="pill">
          <HostIcon host={t.host} size={12} />
          {hostName(t.host)}
        </span>
        {t.pr && <PRChip pr={t.pr} />}
        {t.status === "done" && t.window && (
          <span className="pill">
            <TerminalWindow size={12} />
            Window open
          </span>
        )}
        {where && (
          <span className="pill shrink">
            <FolderSimple size={12} />
            <span>{where}</span>
          </span>
        )}
      </div>
    </button>
  );
}
