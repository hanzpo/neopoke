import { ArrowRight, CalendarBlank, DotsThree, Plus, Robot, Trash } from "@phosphor-icons/react";
import { useCallback, useEffect, useState, type ReactNode } from "react";
import type { Api, Todo, TodoEdit, Todos } from "./api.ts";
import { IconButton, Menu, MenuItem, STATUS_WORD, StatusIcon } from "./ui.tsx";

const target = (t: Todo) => (t.id ? `^${t.id}` : String(t.line));
const section = (t: Todo) => t.heading.at(-1) ?? "";

/** to do.md as a list: one section per heading, rows you tick, edit, date, move, or hand to an agent. */
export function TasksView({
  api,
  live,
  onOpenTask,
  onTasksChanged,
  extra,
}: {
  api: Api;
  live: number;
  onOpenTask: (id: number) => void;
  onTasksChanged: () => void;
  extra: ReactNode;
}) {
  const [data, setData] = useState<Todos | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [showDone, setShowDone] = useState(false);
  const [adding, setAdding] = useState<string | null>(null);
  const load = useCallback(() => {
    api.todos().then(
      (d) => (setData(d), setError(null)),
      (e: Error) => setError(e.message),
    );
  }, [api]);
  useEffect(load, [load, live]);
  useEffect(() => {
    const t = setInterval(() => !document.hidden && load(), 20_000);
    return () => clearInterval(t);
  }, [load]);

  const patch = (t: Todo, change: Partial<Todo>) =>
    setData((d) => d && { ...d, items: d.items.map((x) => (x.line === t.line && x.path === t.path ? { ...x, ...change } : x)) });
  const edit = (t: Todo, e: TodoEdit, optimistic?: Partial<Todo>) => {
    if (optimistic) patch(t, optimistic);
    api.editTodo(target(t), e).then(load, (err: Error) => (setError(err.message), load()));
  };
  const run = (t: Todo) => {
    patch(t, { task: { id: 0, status: "queued", kind: "ephemeral", title: null, progress: null } });
    api.runTodo(target(t)).then(
      () => (load(), onTasksChanged()),
      (err: Error) => (setError(err.message), load()),
    );
  };
  const add = (text: string, under: string) => {
    if (!text.trim()) return setAdding(null);
    api.addTodo(text.trim(), under || undefined).then(load, (err: Error) => setError(err.message));
  };

  const items = data?.items ?? [];
  const headings = data?.headings ?? [];
  const sections = [...headings, ...[...new Set(items.map(section))].filter((h) => !headings.includes(h))];
  const open = items.filter((t) => !t.done).length;

  return (
    <>
      <header className="view-head">
        <h1 className="view-title">Tasks</h1>
        <div className="tabs" role="tablist">
          <button role="tab" aria-selected={!showDone} className={!showDone ? "on" : ""} onClick={() => setShowDone(false)}>
            Open
            {data && <span className="tab-count">{open}</span>}
          </button>
          <button role="tab" aria-selected={showDone} className={showDone ? "on" : ""} onClick={() => setShowDone(true)}>
            All
          </button>
        </div>
        <span className="grow" />
        <button className="btn btn-secondary" onClick={() => setAdding(headings[0] ?? "")}>
          <Plus size={14} />
          <span className="btn-label">Add</span>
        </button>
        {extra}
      </header>
      <div className="view-body view-tasks">
        {error && <div className="banner">{error}</div>}
        {!data && !error && (
          <div className="list">
            <div className="group-head skeleton" />
          </div>
        )}
        {data && (
          <div className="list">
            {sections.map((h) => {
              const rows = items.filter((t) => section(t) === h && (showDone || !t.done));
              if (!rows.length && adding !== h && !headings.includes(h)) return null;
              return (
                <section key={h}>
                  <div className="group-head">
                    <span className="group-title">{h || "To do"}</span>
                    <span className="count">{rows.filter((t) => !t.done).length}</span>
                    <span className="column-actions">
                      <IconButton label={`Add to ${h || "To do"}`} className="small" onClick={() => setAdding(h)}>
                        <Plus size={14} />
                      </IconButton>
                    </span>
                  </div>
                  {rows.map((t) => (
                    <TodoRow key={`${t.line}-${t.text}`} t={t} headings={headings} onEdit={(e, o) => edit(t, e, o)} onRun={() => run(t)} onOpenTask={onOpenTask} />
                  ))}
                  {adding === h && <AddRow onDone={(text) => (add(text, h), setAdding(null))} />}
                </section>
              );
            })}
          </div>
        )}
      </div>
    </>
  );
}

function AddRow({ onDone }: { onDone: (text: string) => void }) {
  return (
    <div className="row todo-row adding">
      <span className="todo-check" />
      <input
        className="todo-input"
        autoFocus
        placeholder="New to-do"
        onKeyDown={(e) => {
          if (e.key === "Enter") onDone(e.currentTarget.value);
          if (e.key === "Escape") onDone("");
        }}
        onBlur={(e) => onDone(e.currentTarget.value)}
      />
    </div>
  );
}

export function TodoRow({
  t,
  headings,
  onEdit,
  onRun,
  onOpenTask,
}: {
  t: Todo;
  headings: string[];
  onEdit: (e: TodoEdit, optimistic?: Partial<Todo>) => void;
  onRun: () => void;
  onOpenTask: (id: number) => void;
}) {
  const [editing, setEditing] = useState(false);
  const [dating, setDating] = useState(false);
  const due = t.fields.due;
  const today = new Date().toISOString().slice(0, 10);
  const task = t.task;
  return (
    <div className={`row todo-row ${t.done ? "done" : ""}`}>
      <button
        className={`todo-check ${t.done ? "on" : ""}`}
        aria-label={t.done ? "Mark not done" : "Mark done"}
        onClick={() => onEdit(t.done ? { untick: true } : { tick: true }, { done: !t.done })}
      >
        {t.done && <StatusIcon status="done" />}
      </button>
      {editing ? (
        <input
          className="todo-input"
          autoFocus
          defaultValue={t.text}
          onKeyDown={(e) => {
            if (e.key === "Enter") e.currentTarget.blur();
            if (e.key === "Escape") (e.currentTarget.value = t.text), e.currentTarget.blur();
          }}
          onBlur={(e) => {
            setEditing(false);
            const v = e.currentTarget.value.trim();
            if (v && v !== t.text) onEdit({ text: v }, { text: v });
          }}
        />
      ) : (
        <span className="row-title todo-text" onClick={() => setEditing(true)}>
          {t.text}
        </span>
      )}
      <span className="todo-meta">
        {task && task.id > 0 && (
          <button className="pill pill-btn" onClick={() => onOpenTask(task.id)} title={task.progress ?? undefined}>
            <StatusIcon status={task.status} />#{task.id} {STATUS_WORD[task.status]}
          </button>
        )}
        {task && task.id === 0 && (
          <span className="pill">
            <StatusIcon status="queued" />
            Starting
          </span>
        )}
        {dating ? (
          <input
            type="date"
            className="pill pill-date"
            autoFocus
            defaultValue={due}
            onBlur={(e) => {
              setDating(false);
              const v = e.currentTarget.value;
              if (v !== (due ?? "")) onEdit({ fields: { due: v } }, { fields: { ...t.fields, due: v } });
            }}
            onKeyDown={(e) => (e.key === "Enter" || e.key === "Escape") && e.currentTarget.blur()}
          />
        ) : (
          due && (
            <button className={`pill pill-btn ${!t.done && due < today ? "late" : ""}`} onClick={() => setDating(true)}>
              <CalendarBlank size={12} />
              {shortDate(due)}
            </button>
          )
        )}
        {!t.done && !task ? (
          <button className="btn btn-subtle todo-run" onClick={onRun} title="Start an agent on this">
            <Robot size={14} />
            <span className="btn-label">Run with agent</span>
          </button>
        ) : (
          <span className="todo-run-slot" aria-hidden />
        )}
        <Menu
          align="end"
          button={(_o, toggle) => (
            <IconButton label="More" className="small todo-more" onClick={toggle}>
              <DotsThree size={16} weight="bold" />
            </IconButton>
          )}
        >
          {(close) => (
            <>
              {!t.done && !task && <MenuItem icon={<Robot size={14} />} label="Run with agent" onClick={() => (onRun(), close())} />}
              <MenuItem icon={<CalendarBlank size={14} />} label={due ? "Change due date" : "Set due date"} onClick={() => (setDating(true), close())} />
              {headings
                .filter((h) => h !== t.heading.at(-1))
                .map((h) => (
                  <MenuItem key={h} icon={<ArrowRight size={14} />} label={`Move to ${h}`} onClick={() => (onEdit({ move_under: h }), close())} />
                ))}
              <MenuItem icon={<Trash size={14} />} label="Delete" onClick={() => (onEdit({ delete: true }), close())} />
            </>
          )}
        </Menu>
      </span>
    </div>
  );
}

export function shortDate(iso: string) {
  const d = new Date(`${iso.slice(0, 10)}T12:00:00`);
  const days = Math.round((d.getTime() - new Date(new Date().toDateString()).getTime() - 12 * 3600_000) / 86400_000);
  if (days === 0) return "Today";
  if (days === 1) return "Tomorrow";
  if (days === -1) return "Yesterday";
  return d.toLocaleDateString([], { month: "short", day: "numeric" });
}
