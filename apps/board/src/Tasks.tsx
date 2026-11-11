import {
  DndContext,
  DragOverlay,
  MouseSensor,
  TouchSensor,
  closestCenter,
  useDroppable,
  useSensor,
  useSensors,
  type DragEndEvent,
  type DragStartEvent,
  type DraggableSyntheticListeners,
} from "@dnd-kit/core";
import { SortableContext, useSortable, verticalListSortingStrategy } from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import {
  ArrowDown,
  ArrowRight,
  ArrowUp,
  ArrowsDownUp,
  CalendarBlank,
  CaretDown,
  CaretRight,
  Check,
  DotsThree,
  PencilSimple,
  Plus,
  Robot,
  Trash,
  X,
} from "@phosphor-icons/react";
import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent, type ReactNode } from "react";
import type { Api, Todo, TodoEdit, Todos } from "./api.ts";
import { iso, nextWeek, parseDue, shortDate } from "./dates.ts";
import { IconButton, Menu, MenuItem, STATUS_WORD, StatusIcon } from "./ui.tsx";

export { shortDate };

export const target = (t: Todo) => (t.id ? `^${t.id}` : String(t.line));
const section = (t: Todo) => t.heading.at(-1) ?? "";
const key = (t: Todo) => `t:${t.line}`;

type Sort = "manual" | "due" | "name";
const SORTS: { id: Sort; name: string }[] = [
  { id: "manual", name: "Manual" },
  { id: "due", name: "Due date" },
  { id: "name", name: "Name" },
];

function stored<T>(name: string, fallback: T): T {
  try {
    const v = localStorage.getItem(name);
    return v ? (JSON.parse(v) as T) : fallback;
  } catch {
    return fallback;
  }
}
function store(name: string, v: unknown) {
  try {
    localStorage.setItem(name, JSON.stringify(v));
  } catch {}
}

type Node = { t: Todo; children: Todo[] };

/** Top-level items with the items indented under them, per list, in file order. */
function tree(items: Todo[]): Map<string, Node[]> {
  const out = new Map<string, Node[]>();
  for (const t of items) {
    const list = section(t);
    const nodes = out.get(list) ?? [];
    const parent = nodes.at(-1);
    if (t.indent > 0 && parent && parent.t.line < t.line) parent.children.push(t);
    else nodes.push({ t, children: [] });
    out.set(list, nodes);
  }
  return out;
}

function sorted(nodes: Node[], sort: Sort) {
  if (sort === "manual") return nodes;
  return [...nodes].sort((a, b) =>
    sort === "name"
      ? a.t.text.localeCompare(b.t.text)
      : (a.t.fields.due ?? "9999").localeCompare(b.t.fields.due ?? "9999") || a.t.line - b.t.line,
  );
}

export type Toast = { text: string; undo?: () => void };

/** Edits shared by Tasks and Today: optimistic changes, and undo for ticks and deletes. */
export function useTodoActions(
  api: Api,
  load: () => void,
  setData: (f: (d: Todos | null) => Todos | null) => void,
  onError: (e: string) => void,
) {
  const [toast, setToast] = useState<Toast | null>(null);
  const patch = useCallback(
    (t: Todo, change: Partial<Todo> | null) =>
      setData(
        (d) =>
          d && {
            ...d,
            items:
              change === null
                ? d.items.filter((x) => x.line !== t.line)
                : d.items.map((x) => (x.line === t.line ? { ...x, ...change } : x)),
          },
      ),
    [setData],
  );
  const fail = (e: Error) => (onError(e.message), load());
  const edit = async (t: Todo, e: TodoEdit, optimistic?: Partial<Todo>) => {
    if (e.delete) {
      patch(t, null);
      const before = await api.note("to do.md").catch(() => null);
      return api.editTodo(target(t), e).then(async () => {
        load();
        const after = await api.note("to do.md").catch(() => null);
        setToast({
          text: "Deleted",
          undo: before && after ? () => void api.saveNote("to do.md", after.text, after.version, before.text).then(load, fail) : undefined,
        });
      }, fail);
    }
    if (optimistic) patch(t, optimistic);
    api.editTodo(target(t), e).then(load, fail);
    if (e.tick) setToast({ text: "Done", undo: () => void api.editTodo(target(t), { untick: true }).then(load, fail) });
  };
  const run = (t: Todo, after?: () => void) => {
    patch(t, { task: { id: 0, status: "queued", kind: "ephemeral", title: null, progress: null } });
    api.runTodo(target(t)).then(() => (load(), after?.()), fail);
  };
  return { edit, run, toast, setToast };
}

export function ToastBar({ toast, onClose }: { toast: Toast | null; onClose: () => void }) {
  if (!toast) return null;
  if (!toastIds.has(toast)) toastIds.set(toast, ++toastSeq);
  return <ToastItem key={toastIds.get(toast)} toast={toast} onClose={onClose} />;
}
const toastIds = new WeakMap<Toast, number>();
let toastSeq = 0;

/** Sonner's rules: 4s on screen, the clock stops while hovered or while the tab is
 *  hidden, a close button, and a flick down dismisses it. */
function ToastItem({ toast, onClose }: { toast: Toast; onClose: () => void }) {
  const [paused, setPaused] = useState(false);
  const [hidden, setHidden] = useState(document.hidden);
  const [dy, setDy] = useState(0);
  const left = useRef(4000);
  useEffect(() => {
    const v = () => setHidden(document.hidden);
    document.addEventListener("visibilitychange", v);
    return () => document.removeEventListener("visibilitychange", v);
  }, []);
  useEffect(() => {
    if (paused || hidden) return;
    const start = Date.now();
    const t = setTimeout(onClose, left.current);
    return () => {
      clearTimeout(t);
      left.current -= Date.now() - start;
    };
  }, [paused, hidden, onClose]);
  const drag = (e: React.PointerEvent<HTMLDivElement>) => {
    if ((e.target as HTMLElement).closest("button")) return;
    const y0 = e.clientY;
    const t0 = Date.now();
    e.currentTarget.setPointerCapture(e.pointerId);
    const move = (m: PointerEvent) => setDy(Math.max(0, m.clientY - y0));
    const up = (u: PointerEvent) => {
      removeEventListener("pointermove", move);
      removeEventListener("pointerup", up);
      const d = u.clientY - y0;
      if (d > 40 || d / Math.max(1, Date.now() - t0) > 0.11) onClose();
      else setDy(0);
    };
    addEventListener("pointermove", move);
    addEventListener("pointerup", up);
  };
  return (
    <div
      className="toast"
      role="status"
      style={dy ? { transform: `translateY(${dy}px)`, transition: "none" } : undefined}
      onPointerEnter={() => setPaused(true)}
      onPointerLeave={() => setPaused(false)}
      onPointerDown={drag}
    >
      <span>{toast.text}</span>
      {toast.undo && (
        <button
          className="toast-undo"
          onClick={() => {
            toast.undo?.();
            onClose();
          }}
        >
          Undo
        </button>
      )}
      <IconButton label="Dismiss" className="small toast-close" onClick={onClose}>
        <X size={12} />
      </IconButton>
    </div>
  );
}

/** to do.md as lists you can make, rename, reorder and collapse, with to-dos you drag
 *  between them, tick, edit, date, sort, and hand to an agent. */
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
  const [naming, setNaming] = useState<string | null>(null);
  const [newList, setNewList] = useState(false);
  const [collapsed, setCollapsed] = useState<string[]>(() => stored("todo-collapsed", []));
  const [sorts, setSorts] = useState<Record<string, Sort>>(() => stored("todo-sorts", {}));
  const [dragging, setDragging] = useState<Todo | null>(null);
  const [over, setOver] = useState<string | null>(null);
  useEffect(() => store("todo-collapsed", collapsed), [collapsed]);
  useEffect(() => store("todo-sorts", sorts), [sorts]);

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
  const { edit, run, toast, setToast } = useTodoActions(api, load, setData, setError);
  const failed = (e: Error) => (setError(e.message), load());

  const items = useMemo(() => (data?.items ?? []).filter((t) => showDone || !t.done || t.indent > 0), [data, showDone]);
  const nodes = useMemo(() => tree(items), [items]);
  const headings = data?.headings ?? [];
  const lists = [...headings, ...[...nodes.keys()].filter((h) => !headings.includes(h))];
  const open = (data?.items ?? []).filter((t) => !t.done).length;
  const byKey = new Map(items.map((t) => [key(t), t]));

  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 5 } }),
    useSensor(TouchSensor, { activationConstraint: { delay: 250, tolerance: 8 } }),
  );

  const add = (raw: string, list: string) => {
    setAdding(null);
    const { text, due } = parseDue(raw);
    if (!text) return;
    api.addTodo(text, list || undefined, due ? { due } : undefined).then(load, failed);
  };
  const listOp = (b: Parameters<Api["lists"]>[0]) => api.lists(b).then(load, failed);

  const onDragStart = (e: DragStartEvent) => setDragging(byKey.get(String(e.active.id)) ?? null);
  const onDragEnd = (e: DragEndEvent) => {
    setDragging(null);
    setOver(null);
    const moving = byKey.get(String(e.active.id));
    const overId = e.over ? String(e.over.id) : null;
    if (!moving || !overId || overId === e.active.id) return;
    let list: string;
    let before = "";
    if (overId.startsWith("list:")) {
      list = overId.slice(5);
    } else {
      const o = byKey.get(overId);
      if (!o) return;
      list = section(o);
      const sort = sorts[list] ?? "manual";
      const visible = sorted(nodes.get(list) ?? [], sort).map((n) => n.t);
      if (sort === "manual") {
        const from = visible.findIndex((x) => x.line === moving.line);
        const to = visible.findIndex((x) => x.line === o.line);
        if (from >= 0 && from < to) before = visible[to + 1] ? target(visible[to + 1]!) : "";
        else before = target(o);
      }
    }
    if (section(moving) === list && !before && (sorts[list] ?? "manual") !== "manual") return;
    setData((d) => {
      if (!d) return d;
      const rest = d.items.filter((x) => x.line !== moving.line);
      const moved = { ...moving, heading: [...moving.heading.slice(0, -1), list] };
      const at = before ? rest.findIndex((x) => target(x) === before) : rest.findLastIndex((x) => section(x) === list) + 1;
      rest.splice(at < 0 ? rest.length : at, 0, moved);
      return { ...d, items: rest };
    });
    api.moveTodo(target(moving), { list, before: before || undefined, version: data?.version }).then(load, failed);
  };

  const focusRow = (from: HTMLElement, step: number) => {
    const rows = [...document.querySelectorAll<HTMLElement>(".view-tasks .todo-row[tabindex]")];
    const i = rows.indexOf(from);
    rows[Math.max(0, Math.min(rows.length - 1, i + step))]?.focus();
  };

  return (
    <>
      <header className="view-head">
        <h1 className="view-title">To-dos</h1>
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
        <button className="btn btn-subtle hide-sm" onClick={() => setNewList(true)}>
          <Plus size={14} />
          <span className="btn-label">New list</span>
        </button>
        <button className="btn btn-secondary" onClick={() => setAdding(lists[0] ?? "")}>
          <Plus size={14} />
          <span className="btn-label">Add to-do</span>
        </button>
        {extra}
      </header>
      <div className="view-body view-tasks">
        {error && (
          <div className="banner">
            {error}
            <IconButton label="Dismiss" className="small" onClick={() => setError(null)}>
              <X size={12} />
            </IconButton>
          </div>
        )}
        {!data && !error && (
          <div className="list">
            <div className="group-head skeleton" />
          </div>
        )}
        {data && (
          <DndContext
            sensors={sensors}
            collisionDetection={closestCenter}
            onDragStart={onDragStart}
            onDragOver={(e) => setOver(e.over ? String(e.over.id) : null)}
            onDragCancel={() => (setDragging(null), setOver(null))}
            onDragEnd={onDragEnd}
          >
            <div className="list">
              {lists.map((h, li) => {
                const sort = sorts[h] ?? "manual";
                const rows = sorted(nodes.get(h) ?? [], sort);
                const shut = collapsed.includes(h);
                const real = headings.includes(h);
                const count = rows.filter((n) => !n.t.done).length;
                const overList = over === `list:${h}` || (!!over && byKey.get(over) && section(byKey.get(over)!) === h);
                return (
                  <ListSection key={h} id={`list:${h}`} active={!!dragging && !!overList}>
                    <div className="group-head list-head">
                      <IconButton
                        label={shut ? "Expand" : "Collapse"}
                        className="small list-caret"
                        onClick={() => setCollapsed((c) => (shut ? c.filter((x) => x !== h) : [...c, h]))}
                      >
                        {shut ? <CaretRight size={12} weight="bold" /> : <CaretDown size={12} weight="bold" />}
                      </IconButton>
                      {naming === h ? (
                        <input
                          className="list-name-input"
                          autoFocus
                          defaultValue={h}
                          onBlur={(e) => {
                            setNaming(null);
                            const to = e.currentTarget.value.trim();
                            if (to && to !== h) void listOp({ op: "rename", name: h, to });
                          }}
                          onKeyDown={(e) => {
                            if (e.key === "Enter") e.currentTarget.blur();
                            if (e.key === "Escape") setNaming(null);
                          }}
                        />
                      ) : (
                        <span className="group-title" onDoubleClick={() => real && setNaming(h)}>
                          {h || "To do"}
                        </span>
                      )}
                      <span className="count">{count}</span>
                      <span className="column-actions">
                        <Menu
                          align="end"
                          button={(_o, toggle) => (
                            <IconButton
                              label={`Sort: ${SORTS.find((s) => s.id === sort)!.name}`}
                              className={`small ${sort !== "manual" ? "on" : ""}`}
                              onClick={toggle}
                            >
                              <ArrowsDownUp size={14} />
                            </IconButton>
                          )}
                        >
                          {(close) =>
                            SORTS.map((s) => (
                              <MenuItem
                                key={s.id}
                                label={s.name}
                                checked={s.id === sort}
                                onClick={() => (setSorts((x) => ({ ...x, [h]: s.id })), close())}
                              />
                            ))
                          }
                        </Menu>
                        <IconButton
                          label={`Add to ${h || "To do"}`}
                          className="small"
                          onClick={() => (setCollapsed((c) => c.filter((x) => x !== h)), setAdding(h))}
                        >
                          <Plus size={14} />
                        </IconButton>
                        {real && (
                          <Menu
                            align="end"
                            button={(_o, toggle) => (
                              <IconButton label="List actions" className="small" onClick={toggle}>
                                <DotsThree size={16} weight="bold" />
                              </IconButton>
                            )}
                          >
                            {(close) => (
                              <>
                                <MenuItem icon={<PencilSimple size={14} />} label="Rename" onClick={() => (setNaming(h), close())} />
                                {li > 0 && (
                                  <MenuItem
                                    icon={<ArrowUp size={14} />}
                                    label="Move up"
                                    onClick={() => (void listOp({ op: "move", name: h, before: lists[li - 1] }), close())}
                                  />
                                )}
                                {li < headings.length - 1 && (
                                  <MenuItem
                                    icon={<ArrowDown size={14} />}
                                    label="Move down"
                                    onClick={() => (void listOp({ op: "move", name: h, before: headings[li + 2] ?? "" }), close())}
                                  />
                                )}
                                <MenuItem
                                  icon={<Trash size={14} />}
                                  label="Delete list"
                                  onClick={() => {
                                    close();
                                    const n = (data.items ?? []).filter((t) => section(t) === h).length;
                                    if (!n || confirm(`Delete “${h}” and its ${n} to-do${n === 1 ? "" : "s"}? nsync keeps its history.`))
                                      void listOp({ op: "delete", name: h });
                                  }}
                                />
                              </>
                            )}
                          </Menu>
                        )}
                      </span>
                    </div>
                    {!shut && (
                      <SortableContext items={rows.map((n) => key(n.t))} strategy={verticalListSortingStrategy}>
                        {rows.map((n) => (
                          <SortableTodo
                            key={key(n.t)}
                            node={n}
                            lists={headings}
                            dropBefore={over === key(n.t) && !!dragging && dragging.line !== n.t.line}
                            onEdit={(t, e, o) => void edit(t, e, o)}
                            onRun={(t) => run(t, onTasksChanged)}
                            onOpenTask={onOpenTask}
                            onKey={focusRow}
                          />
                        ))}
                        {!rows.length && adding !== h && <div className="list-drop">{dragging ? "Drop here" : "Empty"}</div>}
                      </SortableContext>
                    )}
                    {adding === h && <AddRow onDone={(text) => add(text, h)} />}
                  </ListSection>
                );
              })}
              {newList ? (
                <div className="group-head list-head">
                  <span className="list-caret-space" />
                  <input
                    className="list-name-input"
                    autoFocus
                    placeholder="List name"
                    onBlur={(e) => {
                      setNewList(false);
                      const name = e.currentTarget.value.trim();
                      if (name) void listOp({ op: "add", name });
                    }}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") e.currentTarget.blur();
                      if (e.key === "Escape") ((e.currentTarget.value = ""), e.currentTarget.blur());
                    }}
                  />
                </div>
              ) : (
                <button className="row new-list" onClick={() => setNewList(true)}>
                  <Plus size={14} />
                  New list
                </button>
              )}
            </div>
            <DragOverlay dropAnimation={null}>{dragging && <div className="row todo-row drag-ghost">{dragging.text}</div>}</DragOverlay>
          </DndContext>
        )}
      </div>
      <ToastBar toast={toast} onClose={() => setToast(null)} />
    </>
  );
}

function ListSection({ id, active, children }: { id: string; active: boolean; children: ReactNode }) {
  const { setNodeRef } = useDroppable({ id });
  return (
    <section ref={setNodeRef} className={active ? "drop-target" : ""}>
      {children}
    </section>
  );
}

function SortableTodo(p: {
  node: Node;
  lists: string[];
  dropBefore: boolean;
  onEdit: (t: Todo, e: TodoEdit, optimistic?: Partial<Todo>) => void;
  onRun: (t: Todo) => void;
  onOpenTask: (id: number) => void;
  onKey: (from: HTMLElement, step: number) => void;
}) {
  const { t, children } = p.node;
  const { listeners, setNodeRef, transform, transition, isDragging } = useSortable({ id: key(t) });
  const style: CSSProperties = { transform: CSS.Translate.toString(transform), transition };
  return (
    <div ref={setNodeRef} style={style} className={`todo-node ${isDragging ? "is-dragging" : ""} ${p.dropBefore ? "drop-before" : ""}`}>
      <TodoRow
        t={t}
        headings={p.lists}
        onEdit={(e, o) => p.onEdit(t, e, o)}
        onRun={() => p.onRun(t)}
        onOpenTask={p.onOpenTask}
        onKey={p.onKey}
        drag={listeners}
      />
      {children.map((c) => (
        <TodoRow
          key={key(c)}
          t={c}
          headings={p.lists}
          nested
          onEdit={(e, o) => p.onEdit(c, e, o)}
          onRun={() => p.onRun(c)}
          onOpenTask={p.onOpenTask}
          onKey={p.onKey}
        />
      ))}
    </div>
  );
}

export function AddRow({ onDone }: { onDone: (text: string) => void }) {
  const [v, setV] = useState("");
  const due = parseDue(v).due;
  return (
    <div className="row todo-row adding">
      <span className="todo-check" />
      <input
        className="todo-input"
        autoFocus
        value={v}
        placeholder="New to-do, e.g. essay fri"
        onChange={(e) => setV(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter") onDone(v);
          if (e.key === "Escape") onDone("");
        }}
        onBlur={() => onDone(v)}
      />
      {due && (
        <span className="pill">
          <CalendarBlank size={12} />
          {shortDate(due)}
        </span>
      )}
    </div>
  );
}

/** Due date choices: the usual ones, a picker, and clear. */
function DueMenu({
  due,
  onPick,
  button,
}: {
  due?: string;
  onPick: (d: string) => void;
  button: (open: boolean, toggle: () => void) => ReactNode;
}) {
  const [picking, setPicking] = useState(false);
  const today = new Date();
  return (
    <Menu align="end" button={button}>
      {(close) =>
        picking ? (
          <input
            type="date"
            className="menu-date"
            autoFocus
            defaultValue={due}
            onChange={(e) => e.currentTarget.value && (onPick(e.currentTarget.value), setPicking(false), close())}
            onKeyDown={(e) => e.key === "Escape" && setPicking(false)}
          />
        ) : (
          <>
            <MenuItem label="Today" hint={shortDate(iso(today))} onClick={() => (onPick(iso(today)), close())} />
            <MenuItem
              label="Tomorrow"
              hint={shortDate(iso(new Date(today.getTime() + 86400_000)))}
              onClick={() => (onPick(iso(new Date(today.getTime() + 86400_000))), close())}
            />
            <MenuItem label="Next week" hint={shortDate(iso(nextWeek(today)))} onClick={() => (onPick(iso(nextWeek(today))), close())} />
            <MenuItem label="Pick a date…" onClick={() => setPicking(true)} />
            {due && <MenuItem icon={<X size={14} />} label="Clear" onClick={() => (onPick(""), close())} />}
          </>
        )
      }
    </Menu>
  );
}

/** "Move to…": every list, filtered as you type, and a new list by that name. */
function MoveMenu({
  lists,
  current,
  onMove,
  button,
}: {
  lists: string[];
  current: string;
  onMove: (list: string) => void;
  button: (open: boolean, toggle: () => void) => ReactNode;
}) {
  const [q, setQ] = useState("");
  const shown = lists.filter((l) => l !== current && l.toLowerCase().includes(q.trim().toLowerCase()));
  const fresh = q.trim() && !lists.some((l) => l.toLowerCase() === q.trim().toLowerCase());
  return (
    <Menu align="end" button={button}>
      {(close) => (
        <>
          <input
            className="menu-filter"
            autoFocus
            placeholder="Move to…"
            value={q}
            onChange={(e) => setQ(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && (shown[0] || fresh)) (onMove(shown[0] ?? q.trim()), close());
            }}
          />
          {shown.map((l) => (
            <MenuItem key={l} icon={<ArrowRight size={14} />} label={l} onClick={() => (onMove(l), close())} />
          ))}
          {fresh && <MenuItem icon={<Plus size={14} />} label={`New list “${q.trim()}”`} onClick={() => (onMove(q.trim()), close())} />}
        </>
      )}
    </Menu>
  );
}

export function TodoRow({
  t,
  headings,
  onEdit,
  onRun,
  onOpenTask,
  onKey,
  drag,
  nested,
}: {
  t: Todo;
  headings: string[];
  onEdit: (e: TodoEdit, optimistic?: Partial<Todo>) => void;
  onRun: () => void;
  onOpenTask: (id: number) => void;
  onKey?: (from: HTMLElement, step: number) => void;
  drag?: DraggableSyntheticListeners;
  nested?: boolean;
}) {
  const [editing, setEditing] = useState(false);
  const row = useRef<HTMLDivElement>(null);
  const due = t.fields.due;
  const today = iso(new Date());
  const task = t.task;
  const tick = () => onEdit(t.done ? { untick: true } : { tick: true }, { done: !t.done });
  const keys = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.target !== e.currentTarget) return;
    if (e.key === "j" || e.key === "ArrowDown") (e.preventDefault(), onKey?.(e.currentTarget, 1));
    else if (e.key === "k" || e.key === "ArrowUp") (e.preventDefault(), onKey?.(e.currentTarget, -1));
    else if (e.key === "x") (e.preventDefault(), tick());
    else if (e.key === "Enter") (e.preventDefault(), setEditing(true));
    else if (e.key === "Backspace" || e.key === "Delete") (e.preventDefault(), onKey?.(e.currentTarget, 1), onEdit({ delete: true }));
  };
  return (
    <div
      ref={row}
      className={`row todo-row ${t.done ? "done" : ""} ${nested ? "nested" : ""}`}
      tabIndex={0}
      onKeyDown={keys}
      {...(drag ?? {})}
    >
      <button
        className={`todo-check ${t.done ? "on" : ""}`}
        aria-label={t.done ? "Mark not done" : "Mark done"}
        onClick={tick}
        onPointerDown={(e) => e.stopPropagation()}
      >
        {t.done && <Check size={10} weight="bold" />}
      </button>
      {editing ? (
        <input
          className="todo-input"
          autoFocus
          defaultValue={t.text}
          onPointerDown={(e) => e.stopPropagation()}
          onKeyDown={(e) => {
            e.stopPropagation();
            if (e.key === "Enter") e.currentTarget.blur();
            if (e.key === "Escape") ((e.currentTarget.value = t.text), e.currentTarget.blur());
          }}
          onBlur={(e) => {
            setEditing(false);
            row.current?.focus();
            const v = e.currentTarget.value.trim();
            if (v && v !== t.text) onEdit({ text: v }, { text: v });
          }}
        />
      ) : (
        <span className="row-title todo-text" onClick={() => setEditing(true)}>
          {t.text}
        </span>
      )}
      <span className="todo-meta" onPointerDown={(e) => e.stopPropagation()}>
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
        {due && (
          <DueMenu
            due={due}
            onPick={(d) => onEdit({ fields: { due: d } }, { fields: { ...t.fields, due: d } })}
            button={(_o, toggle) => (
              <button className={`pill pill-btn ${!t.done && due < today ? "late" : ""}`} onClick={toggle}>
                <CalendarBlank size={12} />
                {shortDate(due)}
              </button>
            )}
          />
        )}
        <span className="todo-actions">
          {!t.done && !task && (
            <button className="btn btn-subtle todo-run" onClick={onRun} title="Start an agent on this">
              <Robot size={14} />
              <span className="btn-label">Run with agent</span>
            </button>
          )}
          {!due && (
            <DueMenu
              onPick={(d) => onEdit({ fields: { due: d } }, { fields: { ...t.fields, due: d } })}
              button={(_o, toggle) => (
                <IconButton label="Set due date" className="small todo-more" onClick={toggle}>
                  <CalendarBlank size={14} />
                </IconButton>
              )}
            />
          )}
          <MoveMenu
            lists={headings}
            current={t.heading.at(-1) ?? ""}
            onMove={(l) => onEdit({ move_under: l })}
            button={(_o, toggle) => (
              <IconButton label="Move to list" className="small todo-more" onClick={toggle}>
                <ArrowRight size={14} />
              </IconButton>
            )}
          />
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
                <MenuItem icon={<PencilSimple size={14} />} label="Edit" hint="Enter" onClick={() => (setEditing(true), close())} />
                <MenuItem
                  icon={<Check size={14} />}
                  label={t.done ? "Mark not done" : "Mark done"}
                  hint="X"
                  onClick={() => (tick(), close())}
                />
                <MenuItem icon={<Trash size={14} />} label="Delete" hint="⌫" onClick={() => (onEdit({ delete: true }), close())} />
              </>
            )}
          </Menu>
        </span>
      </span>
    </div>
  );
}
