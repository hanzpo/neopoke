import { DotsThree, Eye, EyeSlash, Play, Plus } from "@phosphor-icons/react";
import type { ReactNode } from "react";
import { HostIcon, hostName } from "./hosts.tsx";
import type { Api, Status, Task, Usage } from "./api.ts";
import { TaskMenu } from "./TaskMenu.tsx";
import { PRChip } from "./pr.tsx";
import { toLoadError } from "./hooks.ts";
import { Button, IconButton, isFinished, Menu, MenuItem, repoShort, StatusIcon, toast, type HiddenControls, agentName, askOf } from "./ui.tsx";
import { UsageCard } from "./UsageCard.tsx";

const COLUMNS: { key: Status; title: string; match: (s: Status) => boolean }[] = [
  { key: "backlog", title: "Backlog", match: (s) => s === "backlog" },
  { key: "queued", title: "Queued", match: (s) => s === "queued" },
  { key: "running", title: "Working", match: (s) => s === "running" },
  { key: "blocked", title: "Needs you", match: (s) => s === "blocked" },
  { key: "awaiting", title: "Awaiting instructions", match: (s) => s === "awaiting" },
  { key: "done", title: "Finished", match: (s) => s === "done" || s === "failed" || s === "stopped" },
];

/** Durable tasks as a board, one column per state. */
export function BoardView(p: {
  api: Api;
  onChanged: () => void;
  tasks: Task[];
  loaded: boolean;
  failed: boolean;
  filtered: boolean;
  onOpen: (id: number) => void;
  onNew: (opts?: { backlog?: boolean }) => void;
  usage: Usage | null;
  names: Record<string, string>;
  main?: string;
  hidden: HiddenControls;
}) {
  const { tasks, loaded, failed, onOpen, onNew, usage, names, main, hidden } = p;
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
                <span className="column-actions">
                  <IconButton label={c.key === "backlog" ? "New backlog task" : "New task"} className="small" onClick={() => onNew(c.key === "backlog" ? { backlog: true } : undefined)}>
                    <Plus size={14} />
                  </IconButton>
                  {c.key === "done" && loaded && (hidden.count > 0 || items.some((t) => isFinished(t.status) && !t.hidden)) && (
                    <Menu
                      align="end"
                      button={(_o, toggle) => (
                        <IconButton label="More" className="small" onClick={toggle}>
                          <DotsThree size={16} weight="bold" />
                        </IconButton>
                      )}
                    >
                      {(close) => (
                        <>
                          {hidden.count > 0 && (
                            <MenuItem
                              icon={hidden.showHidden ? <EyeSlash size={14} /> : <Eye size={14} />}
                              label={hidden.showHidden ? "Don't show hidden" : `Show ${hidden.count} hidden`}
                              onClick={() => (hidden.toggle(), close())}
                            />
                          )}
                          {items.some((t) => isFinished(t.status) && !t.hidden) && (
                            <MenuItem icon={<EyeSlash size={14} />} label="Hide all finished" onClick={() => (hidden.hideAll(), close())} />
                          )}
                        </>
                      )}
                    </Menu>
                  )}
                </span>
              </div>
              <div className="cards">
                {!loaded && !failed && <div className="card skeleton" />}
                {items.map((t) => (
                  <Card
                    key={t.id}
                    api={p.api}
                    t={t}
                    onOpen={() => onOpen(t.id)}
                    onChanged={p.onChanged}
                    menu={<TaskMenu api={p.api} t={t} onOpen={() => onOpen(t.id)} onChanged={p.onChanged} />}
                  />
                ))}
              </div>
            </div>
          );
        })}
      </section>
      {loaded && tasks.length === 0 && (
        <div className="board-empty">
          <p>{p.filtered ? "No matching agents" : "No agents yet"}</p>
          {!p.filtered && (
            <Button variant="secondary" onClick={() => onNew()}>
              <Plus size={14} />
              New agent
            </Button>
          )}
        </div>
      )}
      <div className="mobile-only usage-mobile">
        <UsageCard usage={usage} names={names} main={main} />
      </div>
    </>
  );
}

const DOTS = ["var(--red)", "var(--orange)", "var(--yellow)", "var(--green)", "var(--teal)", "var(--blue)", "var(--indigo)", "var(--accent)"];
const dot = (name: string) => DOTS[[...name].reduce((n, ch) => (n * 31 + ch.charCodeAt(0)) >>> 0, 7) % DOTS.length];

function Card({ api, t, onOpen, onChanged, menu }: { api: Api; t: Task; onOpen: () => void; onChanged: () => void; menu: ReactNode }) {
  const where = repoShort(t.repo) ?? (t.cwd?.replace(/^\/home\/ubuntu\/projects\/?/, "").replace(/^~\/projects\/?/, "") || null);
  const agent = agentName(t);
  const ask = askOf(t);
  const start = (e: React.MouseEvent) => {
    e.stopPropagation();
    void api.startTask(t.id).then(onChanged, (err: unknown) => toast(toLoadError(err).message));
  };
  return (
    <div
      role="button"
      tabIndex={0}
      className={`card ${t.hidden ? "is-hidden" : ""}`}
      onClick={onOpen}
      onKeyDown={(e) => e.key === "Enter" && e.target === e.currentTarget && onOpen()}
      title={t.goal}
    >
      <div className="card-top">
        <span className="card-key">#{t.id}</span>
        <span className="grow" />
        {t.status === "backlog" && (
          <IconButton label="Start agent" className="small card-start" onClick={start}>
            <Play size={12} weight="fill" />
          </IconButton>
        )}
        {menu}
        <span className="avatar" title={agent}>
          {agent.charAt(0)}
        </span>
      </div>
      <p className="card-title">{t.title ?? t.goal}</p>
      {ask && <p className="card-sub">{ask}</p>}
      <div className="card-meta">
        <span className="pill round" title={hostName(t.host)}>
          <HostIcon host={t.host} size={12} />
        </span>
        {t.status === "failed" && (
          <span className="pill">
            <i className="pill-dot" style={{ background: "var(--red)" }} />
            Failed
          </span>
        )}
        {t.status === "stopped" && (
          <span className="pill">
            <i className="pill-dot" style={{ background: "var(--text-3)" }} />
            Stopped
          </span>
        )}
        {where && (
          <span className="pill shrink">
            <i className="pill-dot" style={{ background: dot(where) }} />
            <span>{where}</span>
          </span>
        )}
        {t.pr && <PRChip pr={t.pr} />}
      </div>
    </div>
  );
}
