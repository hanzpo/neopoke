import { ArrowsIn, Eye, EyeSlash, Minus, Plus, Rectangle, SquaresFour, X } from "@phosphor-icons/react";
import { useCallback, useEffect, useMemo, useRef, useState, type PointerEvent as RPointerEvent } from "react";
import type { Api, Layout, Task } from "./api.ts";
import { useLiveLine, type LineStore } from "./live.ts";
import { HostIcon, hostName } from "./hosts.tsx";
import { PRChip } from "./pr.tsx";
import { HOSTS } from "./hosts.tsx";
import { TaskMenu } from "./TaskMenu.tsx";
import { toLoadError, useSaver, useStored } from "./hooks.ts";
import { ago, ErrorBanner, IconButton, InlineEdit, isFinished, Menu, MenuItem, STATUS_WORD, StatusIcon, type HiddenControls, agentName, askOf } from "./ui.tsx";

const CARD_W = 280;
const CARD_H = 132;
const GAP = 20;
type Group = Layout["groups"][number];

type Drag =
  | { kind: "pan"; x: number; y: number; ox: number; oy: number }
  | { kind: "card"; id: string; x: number; y: number; ox: number; oy: number; moved: boolean }
  | { kind: "group"; id: string; x: number; y: number; ox: number; oy: number; inside: Record<string, { x: number; y: number }> }
  | { kind: "resize"; id: string; x: number; y: number; ow: number; oh: number };

/** The agents on a free canvas: cards you drag into place and named groups around them, saved on the daemon. */
export function CanvasView({
  api,
  tasks: all,
  lines,
  onOpen,
  hidden,
  onChanged,
}: {
  api: Api;
  tasks: Task[];
  lines: LineStore;
  onOpen: (id: number) => void;
  hidden: HiddenControls;
  onChanged: () => void;
}) {
  const [showFinished, setShowFinished] = useStored("canvas-shows-finished", true);
  const tasks = useMemo(() => all.filter((t) => showFinished || !isFinished(t.status)), [all, showFinished]);
  const finished = all.filter((t) => isFinished(t.status) && !t.hidden).length;
  const [layout, setLayout] = useState<Layout | null>(null);
  const [view, setView] = useStored("canvas-view", { x: 0, y: 0, z: 1 }, isView);
  const [drag, setDrag] = useState<Drag | null>(null);
  const [naming, setNaming] = useState<string | null>(null);
  const surface = useRef<HTMLDivElement>(null);
  const save = useRef<ReturnType<typeof setTimeout>>(undefined);

  const [error, setError] = useState<string | null>(null);
  // A layout that failed to load stays unloaded: placing cards on an empty one would save
  // over the real layout.
  const load = useCallback(() => {
    setError(null);
    return api.canvas().then(setLayout, (e: unknown) => setError(toLoadError(e).message));
  }, [api]);
  useEffect(() => void load(), [load]);
  const send = useSaver(api.saveCanvas, () => setError(null), (e) => setError(`The layout isn't saved: ${e}`));

  const commit = useCallback(
    (next: Layout) => {
      setLayout(next);
      clearTimeout(save.current);
      save.current = setTimeout(() => send(next), 400);
    },
    [send],
  );

  const placed = layout?.cards ?? {};
  const missing = useMemo(() => (layout ? tasks.filter((t) => !layout.cards[String(t.id)]).map((t) => t.id) : []), [tasks, layout]);
  useEffect(() => {
    if (!layout || !missing.length) return;
    commit({ ...layout, cards: { ...layout.cards, ...freeSpots(missing, layout) } });
  }, [layout, missing, commit]);

  const toWorld = (cx: number, cy: number) => {
    const r = surface.current!.getBoundingClientRect();
    return { x: (cx - r.left - view.x) / view.z, y: (cy - r.top - view.y) / view.z };
  };

  const onWheel = (e: React.WheelEvent) => {
    if (e.ctrlKey || e.metaKey) {
      const r = surface.current!.getBoundingClientRect();
      const px = e.clientX - r.left;
      const py = e.clientY - r.top;
      const z = clamp(view.z * Math.exp(-e.deltaY * 0.01), 0.3, 2);
      setView({ z, x: px - ((px - view.x) * z) / view.z, y: py - ((py - view.y) * z) / view.z });
    } else {
      setView((v) => ({ ...v, x: v.x - e.deltaX, y: v.y - e.deltaY }));
    }
  };
  useEffect(() => {
    const el = surface.current;
    if (!el) return;
    const stop = (e: WheelEvent) => e.preventDefault();
    el.addEventListener("wheel", stop, { passive: false });
    return () => el.removeEventListener("wheel", stop);
  }, [layout]);

  const start = (e: RPointerEvent, d: Drag) => {
    e.stopPropagation();
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
    setDrag(d);
  };
  const onMove = (e: RPointerEvent) => {
    if (!drag || !layout) return;
    const dx = (e.clientX - drag.x) / (drag.kind === "pan" ? 1 : view.z);
    const dy = (e.clientY - drag.y) / (drag.kind === "pan" ? 1 : view.z);
    if (drag.kind === "pan") return setView((v) => ({ ...v, x: drag.ox + dx, y: drag.oy + dy }));
    if (drag.kind === "card") {
      if (!drag.moved && Math.hypot(dx, dy) < 4) return;
      if (!drag.moved) setDrag({ ...drag, moved: true });
      return setLayout({ ...layout, cards: { ...layout.cards, [drag.id]: { x: snap(drag.ox + dx), y: snap(drag.oy + dy) } } });
    }
    if (drag.kind === "group") {
      const cards = { ...layout.cards };
      for (const [id, p] of Object.entries(drag.inside)) cards[id] = { x: snap(p.x + dx), y: snap(p.y + dy) };
      return setLayout({ cards, groups: layout.groups.map((g) => (g.id === drag.id ? { ...g, x: snap(drag.ox + dx), y: snap(drag.oy + dy) } : g)) });
    }
    setLayout({ ...layout, groups: layout.groups.map((g) => (g.id === drag.id ? { ...g, w: Math.max(240, snap(drag.ow + dx)), h: Math.max(160, snap(drag.oh + dy)) } : g)) });
  };
  const onUp = () => {
    if (!drag || !layout) return setDrag(null);
    if (drag.kind === "card" && !drag.moved) {
      setDrag(null);
      return onOpen(Number(drag.id));
    }
    setDrag(null);
    if (drag.kind !== "pan") commit(layout);
  };

  const addGroup = () => {
    if (!layout || !surface.current) return;
    const r = surface.current.getBoundingClientRect();
    const c = toWorld(r.left + r.width / 2, r.top + r.height / 2);
    const id = `g-${Date.now().toString(36)}`;
    commit({ ...layout, groups: [...layout.groups, { id, name: "New group", x: snap(c.x - 300), y: snap(c.y - 180), w: 600, h: 360 }] });
    setNaming(id);
  };
  const fit = () => {
    if (!surface.current) return;
    const boxes = [...Object.values(placed).map((p) => ({ x: p.x, y: p.y, w: CARD_W, h: CARD_H })), ...(layout?.groups ?? [])];
    if (!boxes.length) return setView({ x: 0, y: 0, z: 1 });
    const minX = Math.min(...boxes.map((b) => b.x));
    const minY = Math.min(...boxes.map((b) => b.y));
    const maxX = Math.max(...boxes.map((b) => b.x + b.w));
    const maxY = Math.max(...boxes.map((b) => b.y + b.h));
    const r = surface.current.getBoundingClientRect();
    const z = clamp(Math.min((r.width - 80) / (maxX - minX), (r.height - 80) / (maxY - minY)), 0.3, 1);
    setView({ z, x: (r.width - (maxX - minX) * z) / 2 - minX * z, y: (r.height - (maxY - minY) * z) / 2 - minY * z });
  };

  if (!layout)
    return error ? (
      <div className="canvas">
        <div className="banner" role="alert">
          {error}
          <button className="btn btn-secondary small" onClick={() => void load()}>
            Try again
          </button>
        </div>
      </div>
    ) : (
      <div className="canvas skeleton" />
    );

  return (
    <div
      ref={surface}
      className={`canvas ${drag?.kind === "pan" ? "panning" : ""}`}
      onWheel={onWheel}
      onPointerDown={(e) => start(e, { kind: "pan", x: e.clientX, y: e.clientY, ox: view.x, oy: view.y })}
      onPointerMove={onMove}
      onPointerUp={onUp}
      onPointerCancel={onUp}
      style={{ backgroundPosition: `${view.x}px ${view.y}px`, backgroundSize: `${24 * view.z}px ${24 * view.z}px` }}
    >
      <ErrorBanner error={error} />
      <div className="canvas-world" style={{ transform: `translate(${view.x}px, ${view.y}px) scale(${view.z})` }}>
        {layout.groups.map((g) => (
          <section key={g.id} className="frame" style={{ left: g.x, top: g.y, width: g.w, height: g.h }}>
            <header
              className="frame-head"
              onPointerDown={(e) => {
                if (naming === g.id) return;
                const inside: Record<string, { x: number; y: number }> = {};
                for (const [id, p] of Object.entries(placed)) if (contains(g, p)) inside[id] = p;
                start(e, { kind: "group", id: g.id, x: e.clientX, y: e.clientY, ox: g.x, oy: g.y, inside });
              }}
              onDoubleClick={() => setNaming(g.id)}
            >
              {naming === g.id ? (
                <InlineEdit
                  className="frame-name-input"
                  value={g.name}
                  onPointerDown={(e) => e.stopPropagation()}
                  onCommit={(name) => {
                    setNaming(null);
                    if (name && name !== g.name) commit({ ...layout, groups: layout.groups.map((x) => (x.id === g.id ? { ...x, name } : x)) });
                  }}
                  onCancel={() => setNaming(null)}
                />
              ) : (
                <span className="frame-name">{g.name}</span>
              )}
              <span className="count">{Object.values(placed).filter((p) => contains(g, p)).length}</span>
              <IconButton
                label="Remove group"
                className="small frame-remove"
                onPointerDown={(e) => e.stopPropagation()}
                onClick={() => commit({ ...layout, groups: layout.groups.filter((x) => x.id !== g.id) })}
              >
                <X size={12} />
              </IconButton>
            </header>
            <span className="frame-resize" onPointerDown={(e) => start(e, { kind: "resize", id: g.id, x: e.clientX, y: e.clientY, ow: g.w, oh: g.h })} />
          </section>
        ))}
        {tasks.map((t) => {
          const p = placed[String(t.id)];
          if (!p) return null;
          return (
            <article
              key={t.id}
              className={`canvas-card ${drag?.kind === "card" && drag.id === String(t.id) && drag.moved ? "dragging" : ""} ${t.status === "blocked" ? "needs-you" : ""}`}
              style={{ left: p.x, top: p.y, width: CARD_W }}
              onPointerDown={(e) => {
                if (e.target instanceof Element && e.target.closest(".pr-chip")) return e.stopPropagation();
                start(e, { kind: "card", id: String(t.id), x: e.clientX, y: e.clientY, ox: p.x, oy: p.y, moved: false });
              }}
            >
              <div className="card-top">
                <span className="status-label small">
                  <StatusIcon status={t.status} />
                  {STATUS_WORD[t.status]}
                </span>
                <span className="grow" />
                <TaskMenu api={api} t={t} onOpen={() => onOpen(t.id)} onChanged={onChanged} />
                <span className="card-key">#{t.id}</span>
              </div>
              <p className="card-title">{t.title ?? t.goal}</p>
              <CanvasCardLine store={lines} task={t} />
              <div className="card-meta">
                <span className="pill" title={hostName(t.host)}>
                  <HostIcon host={t.host} size={12} />
                  {agentName(t)}
                </span>
                {t.pr && <PRChip pr={t.pr} />}
                <span className="card-time">{ago(t.finished_at ?? t.started_at ?? t.created_at)}</span>
              </div>
            </article>
          );
        })}
      </div>
      <div className="canvas-tools" onPointerDown={(e) => e.stopPropagation()}>
        <Menu
          align="end"
          button={(_o, toggle) => (
            <IconButton label="Finished tasks" className={`canvas-fit ${showFinished && !hidden.showHidden ? "" : "on"}`} onClick={toggle}>
              {showFinished ? <Eye size={14} /> : <EyeSlash size={14} />}
            </IconButton>
          )}
        >
          {(close) => (
            <>
              <MenuItem label="Show finished" checked={showFinished} onClick={() => (setShowFinished(!showFinished), close())} />
              {hidden.count > 0 && <MenuItem label={`Show hidden (${hidden.count})`} checked={hidden.showHidden} onClick={() => (hidden.toggle(), close())} />}
              {finished > 0 && <MenuItem icon={<EyeSlash size={14} />} label={`Hide all finished (${finished})`} onClick={() => (hidden.hideAll(), close())} />}
            </>
          )}
        </Menu>
        <Menu
          align="end"
          button={(_o, toggle) => (
            <button className="btn btn-secondary" onClick={toggle}>
              <SquaresFour size={14} />
              <span className="btn-label">Arrange</span>
            </button>
          )}
        >
          {(close) =>
            (["status", "host", "folder"] as const).map((by) => (
              <MenuItem
                key={by}
                label={`By ${by}`}
                onClick={() => {
                  close();
                  if (layout.groups.length && !confirm("Replace your groups with new ones?")) return;
                  commit(arrange(tasks, by, Math.max(640, (surface.current?.clientWidth ?? 1200) - 48)));
                  setView({ x: 0, y: 0, z: 1 });
                }}
              />
            ))
          }
        </Menu>
        <button className="btn btn-secondary" onClick={addGroup}>
          <Rectangle size={14} />
          <span className="btn-label">Group</span>
        </button>
        <span className="canvas-zoom">
          <IconButton label="Zoom out" className="small" onClick={() => setView((v) => ({ ...v, z: clamp(v.z / 1.2, 0.3, 2) }))}>
            <Minus size={12} />
          </IconButton>
          <span className="canvas-zoom-n">{Math.round(view.z * 100)}%</span>
          <IconButton label="Zoom in" className="small" onClick={() => setView((v) => ({ ...v, z: clamp(v.z * 1.2, 0.3, 2) }))}>
            <Plus size={12} />
          </IconButton>
        </span>
        <IconButton label="Fit everything" className="canvas-fit" onClick={fit}>
          <ArrowsIn size={14} />
        </IconButton>
      </div>
    </div>
  );
}

/** Subscribes only this card to SSE `line` events for its task id. */
function CanvasCardLine({ store, task: t }: { store: LineStore; task: Task }) {
  const live = useLiveLine(store, t.id);
  const line = t.status === "blocked" ? askOf(t) : t.status === "running" ? (live ?? t.progress) : t.status === "awaiting" ? t.result : null;
  if (!line) return null;
  return <p className={`canvas-line ${t.status === "running" ? "mono" : ""}`}>{line}</p>;
}

/** A spot for each new card: the first grid cells, row by row, that overlap no card or group. */
function freeSpots(ids: number[], layout: Layout): Record<string, { x: number; y: number }> {
  const taken = [
    ...Object.values(layout.cards).map((p) => ({ x: p.x, y: p.y, w: CARD_W, h: CARD_H })),
    ...layout.groups.map((g) => ({ x: g.x, y: g.y, w: g.w, h: g.h })),
  ];
  const out: Record<string, { x: number; y: number }> = {};
  let cell = 0;
  for (const id of ids) {
    for (;; cell++) {
      const x = 24 + (cell % 4) * (CARD_W + GAP);
      const y = 24 + Math.floor(cell / 4) * (CARD_H + GAP);
      const box = { x, y, w: CARD_W, h: CARD_H };
      if (!taken.some((t) => box.x < t.x + t.w + GAP && t.x < box.x + box.w + GAP && box.y < t.y + t.h + GAP && t.y < box.y + box.h + GAP)) {
        out[String(id)] = { x, y };
        taken.push(box);
        cell++;
        break;
      }
    }
  }
  return out;
}

const ORDER = ["blocked", "awaiting", "running", "queued", "done", "failed", "stopped"];

/** Every card in a group per status, host or project folder, groups side by side. */
function arrange(tasks: Task[], by: "status" | "host" | "folder", width: number): Layout {
  const name = (t: Task) =>
    by === "status"
      ? isFinished(t.status)
        ? "Finished"
        : STATUS_WORD[t.status]
      : by === "host"
        ? hostName(t.host)
        : t.cwd?.replace(/\/+$/, "").split("/").pop() || "No folder";
  const rank = (t: Task) => (by === "status" ? ORDER.indexOf(t.status) : by === "host" ? HOSTS.findIndex((h) => h.id === (t.host ?? "ec2")) : 0);
  const buckets = new Map<string, Task[]>();
  for (const t of [...tasks].sort((a, b) => rank(a) - rank(b) || b.id - a.id)) {
    const k = name(t);
    buckets.set(k, [...(buckets.get(k) ?? []), t]);
  }
  const keys = [...buckets.keys()];
  if (by === "folder") keys.sort((a, b) => (a === "No folder" ? 1 : b === "No folder" ? -1 : a.localeCompare(b)));
  const out: Layout = { cards: {}, groups: [] };
  let x = 24;
  let y = 64;
  let rowH = 0;
  for (const k of keys) {
    const list = buckets.get(k)!;
    const cols = list.length > 4 ? 2 : 1;
    const w = cols * CARD_W + (cols + 1) * GAP;
    const h = 44 + Math.ceil(list.length / cols) * (CARD_H + GAP) + GAP;
    if (x > 24 && x + w > width) {
      x = 24;
      y += rowH + GAP * 2;
      rowH = 0;
    }
    out.groups.push({ id: `g-${by}-${k}`, name: k, x, y, w, h });
    list.forEach((t, i) => {
      out.cards[String(t.id)] = { x: x + GAP + (i % cols) * (CARD_W + GAP), y: y + 44 + Math.floor(i / cols) * (CARD_H + GAP) };
    });
    x += w + GAP * 2;
    rowH = Math.max(rowH, h);
  }
  return out;
}

const contains = (g: Group, p: { x: number; y: number }) => p.x >= g.x && p.y >= g.y && p.x < g.x + g.w && p.y < g.y + g.h;
const clamp = (n: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, n));
const snap = (n: number) => Math.round(n / 4) * 4;

function isView(v: unknown): boolean {
  const o = v as { x?: unknown; y?: unknown; z?: unknown } | null;
  return !!o && typeof o.x === "number" && typeof o.y === "number" && typeof o.z === "number";
}
