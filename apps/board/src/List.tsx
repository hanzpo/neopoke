import { Eye, EyeSlash } from "@phosphor-icons/react";
import type { Status, Task } from "./api.ts";
import { HostIcon, hostName } from "./hosts.tsx";
import { ago, duration, IconButton, isFinished, StatusIcon, type HiddenControls } from "./ui.tsx";

const GROUPS: { key: Status; title: string; match: (s: Status) => boolean }[] = [
  { key: "blocked", title: "Needs you", match: (s) => s === "blocked" },
  { key: "running", title: "Working", match: (s) => s === "running" },
  { key: "awaiting", title: "Awaiting instructions", match: (s) => s === "awaiting" },
  { key: "queued", title: "Queued", match: (s) => s === "queued" },
  { key: "done", title: "Finished", match: isFinished },
];

/** Every task, agents and quick jobs, as a list grouped by state. */
export function ListView({
  tasks,
  loaded,
  filtered,
  onOpen,
  hidden,
}: {
  tasks: Task[];
  loaded: boolean;
  filtered: boolean;
  onOpen: (id: number) => void;
  hidden: HiddenControls;
}) {
  if (!loaded)
    return (
      <div className="list">
        <div className="group-head skeleton" />
      </div>
    );
  if (!tasks.length && !hidden.count) return <p className="view-empty">{filtered ? "Nothing matches" : "No tasks"}</p>;
  return (
    <div className="list">
      {GROUPS.map((g) => {
        const items = tasks.filter((t) => g.match(t.status));
        const controls = g.key === "done";
        if (!items.length && !(controls && hidden.count)) return null;
        return (
          <section key={g.key}>
            <div className="group-head">
              <StatusIcon status={g.key} />
              <span className="group-title">{g.title}</span>
              <span className="count">{items.length}</span>
              {controls && (
                <span className="column-actions">
                  {hidden.count > 0 && (
                    <IconButton label={hidden.showHidden ? "Don't show hidden" : `Show ${hidden.count} hidden`} className="small" onClick={hidden.toggle}>
                      {hidden.showHidden ? <EyeSlash size={14} /> : <Eye size={14} />}
                    </IconButton>
                  )}
                  {items.some((t) => !t.hidden) && (
                    <IconButton label="Hide finished" className="small" onClick={hidden.hideAll}>
                      <EyeSlash size={14} />
                    </IconButton>
                  )}
                </span>
              )}
            </div>
            {items.map((t) => (
              <button key={t.id} className={`row ${t.hidden ? "is-hidden" : ""}`} onClick={() => onOpen(t.id)}>
                <StatusIcon status={t.status} />
                <span className="row-key">#{t.id}</span>
                <span className="row-text">
                  <span className="row-title">{t.title ?? t.goal}</span>
                  <span className={`row-sub ${t.status === "failed" ? "bad" : ""}`}>{latest(t)}</span>
                </span>
                <span className="row-meta hide-sm row-kind">
                  {t.kind === "durable" ? (
                    <>
                      <HostIcon host={t.host} size={12} />
                      {t.agent_name ?? "Claude"} on {hostName(t.host)}
                    </>
                  ) : (
                    "Quick job"
                  )}
                </span>
                <span className="row-meta hide-sm">{duration(t.started_at, t.finished_at)}</span>
                <span className="row-meta row-time">{ago(t.started_at ?? t.created_at)}</span>
              </button>
            ))}
          </section>
        );
      })}
    </div>
  );
}

const latest = (t: Task) => (t.status === "running" || t.status === "blocked" ? (t.progress ?? "") : (t.result ?? t.error ?? "")).replace(/\s+/g, " ");
