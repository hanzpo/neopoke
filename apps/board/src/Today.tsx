import { Archive, CheckCircle, Copy, EnvelopeSimple, GraduationCap, Plus, Robot, X } from "@phosphor-icons/react";
import { useState, type ReactNode } from "react";
import type { Api } from "./api.ts";
import type { View } from "./Shell.tsx";
import { parseDue } from "./dates.ts";
import { useHotkey, useResource } from "./hooks.ts";
import { AddRow, TodoRow, useTodoActions, type TodoAct } from "./Tasks.tsx";
import { ago, ErrorBanner, IconButton, Menu, MenuItem, StatusIcon, STATUS_WORD, Resizer, toast } from "./ui.tsx";

/** The day at a glance: agents waiting on Hanz, what's due, the calendar, mail that needs him. */
export function TodayView({
  api,
  live,
  onOpenTask,
  onTasksChanged,
  onGo,
  onNewTask,
  extra,
}: {
  api: Api;
  live: number;
  onOpenTask: (id: number) => void;
  onTasksChanged: () => void;
  onGo: (v: View) => void;
  onNewTask: () => void;
  extra: ReactNode;
}) {
  const today = useResource(() => api.today(), { key: "today", every: 30_000, on: live });
  const headings = useResource(() => api.todos().then((d) => d.headings), { key: "todo-headings", on: live }).data ?? [];
  const data = today.data;
  const [adding, setAdding] = useState(false);
  const act: TodoAct = (call, change) => today.act(call, change && ((d) => ({ ...d, todos: change(d.todos) })));
  const { edit, run, failed } = useTodoActions(api, act);

  const archive = (id: string) =>
    void today
      .act(
        () => api.archiveMail(id),
        (d) => ({ ...d, inbox: d.inbox.filter((m) => m.id !== id) }),
      )
      .then((r) => toast({ text: r.archived ? "Archived" : "Removed from Home" }), failed);
  const add = (raw: string) => {
    setAdding(false);
    const { text, due } = parseDue(raw);
    if (!text) return;
    void act(() => api.addTodo(text, headings[0], due ? { due } : undefined)).catch(failed);
  };
  useHotkey("n", () => setAdding(true));

  const date = new Date().toLocaleDateString([], { weekday: "long", month: "long", day: "numeric" });
  const hello = `${greeting(new Date().getHours())}${data?.name ? `, ${data.name}` : ""}`;
  const events = (data?.events ?? []).filter((e) => Date.parse(e.end) > Date.now());
  const days = groupBy(events, (e) => dayName(e.start));

  return (
    <>
      <header className="view-head">
        <h1 className="view-title">Home</h1>
        <span className="grow" />
        <Menu
          align="end"
          button={(_o, toggle) => (
            <button className="btn btn-secondary" onClick={toggle}>
              <Plus size={14} />
              <span className="btn-label">New</span>
            </button>
          )}
        >
          {(close) => (
            <>
              <MenuItem icon={<CheckCircle size={14} />} label="To-do" hint="N" onClick={() => (close(), setAdding(true))} />
              <MenuItem icon={<Robot size={14} />} label="Agent task" hint="C" onClick={() => (close(), onNewTask())} />
            </>
          )}
        </Menu>
        {extra}
      </header>
      <div className="view-body view-today">
        <ErrorBanner error={today.error} />
        {!data && !today.error && <div className="today-grid skeleton" />}
        <div className="hello">
          <h2>{hello}</h2>
          <p>{date}</p>
        </div>
        {data && (
          <div className="today-grid">
            <div className="list">
              {data.waiting.length > 0 && (
                <section>
                  <div className="group-head">
                    <StatusIcon status="blocked" />
                    <span className="group-title">Needs you</span>
                    <span className="count">{data.waiting.length}</span>
                  </div>
                  {data.waiting.map((t) => (
                    <button key={t.id} className="row" onClick={() => onOpenTask(t.id)}>
                      <StatusIcon status={t.status} />
                      <span className="row-key">#{t.id}</span>
                      <span className="row-text">
                        <span className="row-title">{t.title ?? t.goal}</span>
                        <span className="row-sub">
                          {t.status === "blocked" ? (t.progress ?? "").replace(/^waiting on Hanz: /, "") : (t.result ?? STATUS_WORD[t.status])}
                        </span>
                      </span>
                      <span className="row-meta row-time">{ago(t.finished_at ?? t.started_at ?? t.created_at)}</span>
                    </button>
                  ))}
                </section>
              )}
              <section>
                <div className="group-head">
                  <span className="group-title">To do</span>
                  <span className="count">{data.todos.filter((t) => !t.done).length}</span>
                  <span className="column-actions">
                    <button className="btn btn-subtle small" onClick={() => onGo("todos")}>
                      All tasks
                    </button>
                    <IconButton label="Add to-do (N)" className="small" onClick={() => setAdding(true)}>
                      <Plus size={14} />
                    </IconButton>
                  </span>
                </div>
                {adding && <AddRow onDone={add} />}
                {data.todos.map((t) => (
                  <TodoRow key={`${t.line}-${t.text}`} t={t} headings={headings} onEdit={(e, o) => edit(t, e, o)} onRun={() => run(t, onTasksChanged)} onOpenTask={onOpenTask} />
                ))}
                {!data.todos.length && !adding && <p className="list-empty">Nothing due</p>}
              </section>
            </div>
            <div className="list today-side">
              <Resizer name="home-side" edge="left" min={280} max={560} />
              <section>
                <div className="group-head">
                  <span className="group-title">Calendar</span>
                </div>
                {data.events_error && <p className="list-empty">{data.events_error}</p>}
                {!data.events_error && !events.length && <p className="list-empty">Nothing in the next two days</p>}
                {Object.entries(days).map(([day, list]) => (
                  <div key={day}>
                    <div className="day-label">{day}</div>
                    {list.map((e) => (
                      <a key={e.id} className="row event-row" href={e.link || undefined} target="_blank" rel="noreferrer">
                        <span className="event-time">{e.allDay ? "All day" : `${clock(e.start)}`}</span>
                        <span className="row-text">
                          <span className="row-title">{e.summary}</span>
                          {e.location && <span className="row-sub">{e.location}</span>}
                        </span>
                      </a>
                    ))}
                  </div>
                ))}
              </section>
              <section>
                <div className="group-head">
                  <span className="group-title">Deadlines</span>
                  <span className="count">{data.deadlines.length}</span>
                </div>
                {!data.deadlines.length && <p className="list-empty">Nothing due in the next two weeks</p>}
                {data.deadlines.map((d) => (
                  <a key={`${d.course}-${d.title}-${d.due}`} className="row" href={d.url || undefined} target="_blank" rel="noreferrer">
                    <GraduationCap size={14} className="row-icon" />
                    <span className="row-text">
                      <span className="row-title">{d.title}</span>
                      <span className="row-sub">{d.course}</span>
                    </span>
                    <span className={`row-meta ${Date.parse(d.due) - Date.now() < 2 * 86400_000 ? "soon" : ""}`}>{due(d.due)}</span>
                  </a>
                ))}
              </section>
              {data.inbox.length > 0 && (
                <section>
                  <div className="group-head">
                    <span className="group-title">Inbox</span>
                    <span className="count">{data.inbox.length}</span>
                    {!data.can_archive && <ArchiveAccess />}
                  </div>
                  {data.inbox.map((m) => (
                    <div key={m.id} className="row mail-row">
                      <EnvelopeSimple size={14} className="row-icon" />
                      <a className="row-text" href={`https://mail.google.com/mail/u/0/#all/${m.id}`} target="_blank" rel="noreferrer">
                        <span className="row-title">{m.subject || "(no subject)"}</span>
                        <span className="row-sub">{m.from.replace(/<.*>/, "").trim() || m.from}</span>
                      </a>
                      <IconButton label={data.can_archive ? "Archive" : "Remove from Home"} className="small mail-archive" onClick={() => archive(m.id)}>
                        {data.can_archive ? <Archive size={14} /> : <X size={14} />}
                      </IconButton>
                    </div>
                  ))}
                </section>
              )}
            </div>
          </div>
        )}
      </div>
    </>
  );
}

function groupBy<T>(list: T[], key: (t: T) => string): Record<string, T[]> {
  const out: Record<string, T[]> = {};
  for (const x of list) (out[key(x)] ??= []).push(x);
  return out;
}

const clock = (iso: string) => new Date(iso).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });

function dayName(iso: string) {
  const d = new Date(iso);
  const t = new Date();
  if (d.toDateString() === t.toDateString()) return "Today";
  if (d.toDateString() === new Date(t.getTime() + 86400_000).toDateString()) return "Tomorrow";
  return d.toLocaleDateString([], { weekday: "long" });
}

function due(iso: string) {
  const d = new Date(iso);
  const day = dayName(iso);
  const time = d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
  if (day === "Today" || day === "Tomorrow") return `${day}, ${time}`;
  return d.toLocaleDateString([], { weekday: "short", month: "short", day: "numeric" });
}

const greeting = (h: number) => (h >= 5 && h < 12 ? "Good morning" : h >= 12 && h < 17 ? "Good afternoon" : h >= 17 && h < 22 ? "Good evening" : "Good night");

const CONSENT = "cd ~/projects/neopoke/apps/agent && go run ./cmd/neopoke google-consent";

/** Archiving needs Gmail's modify permission, granted once from the laptop. */
function ArchiveAccess() {
  const [copied, setCopied] = useState(false);
  return (
    <span className="column-actions">
      <Menu
        align="end"
        button={(_o, toggle) => (
          <button className="btn btn-subtle small" onClick={toggle}>
            Allow archiving
          </button>
        )}
      >
        {() => (
          <div className="menu-note">
            <p>Archiving needs Gmail's modify permission. Run this on the laptop and approve it in the browser. Until then, the button only removes mail from Home.</p>
            <button className="code-copy" onClick={() => void navigator.clipboard.writeText(CONSENT).then(() => setCopied(true))}>
              <code>{CONSENT}</code>
              <Copy size={13} />
              {copied && <span className="copied">Copied</span>}
            </button>
          </div>
        )}
      </Menu>
    </span>
  );
}
