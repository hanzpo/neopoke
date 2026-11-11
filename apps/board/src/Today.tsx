import { Archive, CheckCircle, Copy, EnvelopeSimple, GraduationCap, Plus, Robot, X } from "@phosphor-icons/react";
import { useCallback, useEffect, useState, type ReactNode } from "react";
import type { Api, Today, Todo, TodoEdit } from "./api.ts";
import type { View } from "./Shell.tsx";
import { parseDue } from "./dates.ts";
import { AddRow, ToastBar, TodoRow } from "./Tasks.tsx";
import { ago, IconButton, Menu, MenuItem, StatusIcon, STATUS_WORD, Resizer } from "./ui.tsx";

const target = (t: Todo) => (t.id ? `^${t.id}` : String(t.line));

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
  const [data, setData] = useState<Today | null>(null);
  const [headings, setHeadings] = useState<string[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [toast, setToast] = useState<{ text: string; undo?: () => void } | null>(null);
  const [adding, setAdding] = useState(false);
  const load = useCallback(() => {
    api.today().then(
      (d) => (setData(d), setError(null)),
      (e: Error) => setError(e.message),
    );
    api.todos().then(
      (d) => setHeadings(d.headings),
      () => {},
    );
  }, [api]);
  useEffect(load, [load, live]);
  useEffect(() => {
    const t = setInterval(() => !document.hidden && load(), 30_000);
    return () => clearInterval(t);
  }, [load]);

  const edit = (t: Todo, e: TodoEdit, optimistic?: Partial<Todo>) => {
    if (e.delete) setData((d) => d && { ...d, todos: d.todos.filter((x) => x.line !== t.line) });
    else if (optimistic) setData((d) => d && { ...d, todos: d.todos.map((x) => (x.line === t.line ? { ...x, ...optimistic } : x)) });
    api.editTodo(target(t), e).then(load, (err: Error) => (setError(err.message), load()));
    if (e.tick) setToast({ text: "Done", undo: () => void api.editTodo(target(t), { untick: true }).then(load) });
  };
  const archive = (id: string) => {
    setData((d) => d && { ...d, inbox: d.inbox.filter((m) => m.id !== id) });
    api.archiveMail(id).then(
      (r) => setToast({ text: r.archived ? "Archived" : "Removed from Home" }),
      (err: Error) => (setError(err.message), load()),
    );
  };
  const add = (raw: string) => {
    setAdding(false);
    const { text, due } = parseDue(raw);
    if (!text) return;
    api.addTodo(text, headings[0], due ? { due } : undefined).then(load, (err: Error) => setError(err.message));
  };
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement;
      if (e.key !== "n" || e.metaKey || e.ctrlKey || e.altKey || el.closest("input, textarea, [contenteditable]")) return;
      e.preventDefault();
      setAdding(true);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);
  const run = (t: Todo) =>
    api.runTodo(target(t)).then(
      () => (load(), onTasksChanged()),
      (err: Error) => setError(err.message),
    );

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
        {error && <div className="banner">{error}</div>}
        {!data && !error && <div className="today-grid skeleton" />}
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
                  <TodoRow key={`${t.line}-${t.text}`} t={t} headings={headings} onEdit={(e, o) => edit(t, e, o)} onRun={() => void run(t)} onOpenTask={onOpenTask} />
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
      <ToastBar toast={toast} onClose={() => setToast(null)} />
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
