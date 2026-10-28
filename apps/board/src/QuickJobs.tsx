import { Eye, EyeSlash, List } from "@phosphor-icons/react";
import type { CSSProperties } from "react";
import type { Task } from "./api.ts";
import { ago, Button, duration, isFinished, Lozenge, StatusIcon, type HiddenControls } from "./ui.tsx";

/** Quick (ephemeral) jobs as a table, with hide controls above it. */
export function QuickJobsView({
  tasks,
  loaded,
  filtered,
  open,
  onOpen,
  hidden,
}: {
  tasks: Task[];
  loaded: boolean;
  filtered: boolean;
  open: number | null;
  onOpen: (id: number) => void;
  hidden: HiddenControls;
}) {
  return (
    <>
      <div className="view-actions">
        {hidden.count > 0 && (
          <Button variant="subtle" onClick={hidden.toggle}>
            {hidden.showHidden ? <EyeSlash size={16} /> : <Eye size={16} />}
            {hidden.showHidden ? "Don't show hidden" : `Show ${hidden.count} hidden`}
          </Button>
        )}
        {tasks.some((t) => isFinished(t.status) && !t.hidden) && (
          <Button variant="subtle" onClick={hidden.hideAll}>
            <EyeSlash size={16} />
            Hide finished
          </Button>
        )}
      </div>
      <QuickTable tasks={tasks} loaded={loaded} filtered={filtered} onOpen={onOpen} active={open} />
    </>
  );
}

function QuickTable(p: { tasks: Task[]; loaded: boolean; filtered: boolean; onOpen: (id: number) => void; active: number | null }) {
  if (!p.loaded) return <div className="table-wrap skeleton" style={{ height: 240 }} />;
  if (!p.tasks.length)
    return (
      <div className="empty-state">
        <List size={28} />
        <p>{p.filtered ? "No quick jobs match." : "No quick jobs yet. neo starts these for small lookups."}</p>
      </div>
    );
  return (
    <div className="table-wrap">
      <table className="table quick-table">
        <thead>
          <tr>
            <th style={{ width: 130 }}>Status</th>
            <th>Job</th>
            <th className="hide-sm">Latest</th>
            <th style={{ width: 110 }} className="hide-sm">
              Started
            </th>
            <th style={{ width: 80 }} className="num hide-sm">
              Took
            </th>
          </tr>
        </thead>
        <tbody>
          {p.tasks.map((t, i) => (
            <tr
              key={t.id}
              className={t.id === p.active ? "active" : ""}
              onClick={() => p.onOpen(t.id)}
              tabIndex={0}
              onKeyDown={(e) => e.key === "Enter" && p.onOpen(t.id)}
              style={{ "--i": Math.min(i, 12) } as CSSProperties}
            >
              <td className="cell-status">
                <span className="hide-sm">
                  <Lozenge key={t.status} status={t.status} />
                </span>
                <span className="mobile-only-inline">
                  <StatusIcon key={t.status} status={t.status} />
                </span>
              </td>
              <td className="cell-title">
                <span className="cell-key">#{t.id}</span> {t.title ?? t.goal}
                {/* On a phone the other columns are gone, so the latest line and time sit under the title. */}
                <span className="cell-sub mobile-only">
                  {[latest(t), ago(t.started_at ?? t.created_at)].filter(Boolean).join(" · ")}
                </span>
              </td>
              <td className="cell-muted hide-sm">
                <span className="clamp">{latest(t)}</span>
              </td>
              <td className="cell-muted hide-sm">{ago(t.started_at ?? t.created_at)}</td>
              <td className="num cell-muted hide-sm">{duration(t.started_at, t.finished_at)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

const latest = (t: Task) => (t.status === "running" ? (t.progress ?? "") : (t.result ?? t.error ?? ""));
