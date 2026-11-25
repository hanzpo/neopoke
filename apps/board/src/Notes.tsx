import { DndContext, DragOverlay, MouseSensor, TouchSensor, pointerWithin, useDraggable, useDroppable, useSensor, useSensors, type CollisionDetection, type DragEndEvent } from "@dnd-kit/core";
import {
  ArrowLeft,
  ArrowRight,
  ArrowsInLineVertical,
  BookOpen,
  CaretDown,
  CaretLeft,
  CaretRight,
  Copy,
  DotsThree,
  FileText,
  Folder,
  FolderPlus,
  FolderSimple,
  MagnifyingGlass,
  NotePencil,
  PencilSimple,
  SortAscending,
  Trash,
  X,
} from "@phosphor-icons/react";
import type { EditorView } from "@codemirror/view";
import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties, type MutableRefObject, type ReactNode } from "react";
import type { Api, Hit, Note, NoteFile } from "./api.ts";
import { baseName, folders as allFolders, freePath, linkTo, parent, planMove, planRename, remap, type Dragged } from "./noteMoves.ts";
import { Editor, refreshLinks, replaceText, type LinkTarget } from "./Editor.tsx";
import { Finder, type FinderItem } from "./Finder.tsx";
import { rank } from "./fuzzy.ts";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { toLoadError, useHotkey, useResource, useSearch, useStored } from "./hooks.ts";
import { ErrorBanner, IconButton, InlineEdit, Menu, MenuItem, Resizer, toast, useDismiss } from "./ui.tsx";

type Tree = { name: string; path: string; notes: Note[]; folders: Tree[]; mtime: number };
type Sort = "name" | "name-desc" | "modified" | "modified-asc";
const SORTS: { id: Sort; label: string }[] = [
  { id: "name", label: "Name (A to Z)" },
  { id: "name-desc", label: "Name (Z to A)" },
  { id: "modified", label: "Modified (new to old)" },
  { id: "modified-asc", label: "Modified (old to new)" },
];

function build(notes: Note[], sort: Sort): Tree {
  const root: Tree = { name: "", path: "", notes: [], folders: [], mtime: 0 };
  for (const n of notes) {
    const parts = n.path.split("/");
    let at = root;
    for (const p of parts.slice(0, -1)) {
      let next = at.folders.find((f) => f.name === p);
      if (!next) at.folders.push((next = { name: p, path: at.path ? `${at.path}/${p}` : p, notes: [], folders: [], mtime: 0 }));
      next.mtime = Math.max(next.mtime, n.mtime);
      at = next;
    }
    at.notes.push(n);
  }
  const byName = (a: string, b: string) => a.localeCompare(b, undefined, { numeric: true, sensitivity: "base" });
  const cmp = <T extends { mtime: number }>(name: (x: T) => string) => (a: T, b: T) =>
    sort === "name" ? byName(name(a), name(b)) : sort === "name-desc" ? byName(name(b), name(a)) : sort === "modified" ? b.mtime - a.mtime : a.mtime - b.mtime;
  const walk = (t: Tree) => {
    t.folders.sort(cmp((f) => f.name));
    t.notes.sort(cmp((n) => n.title));
    t.folders.forEach(walk);
  };
  walk(root);
  return root;
}

const OPEN = "notes-open-folders";

// The smallest folder under the pointer wins, so a nested folder beats its parent and the root.
const innermost: CollisionDetection = (args) =>
  pointerWithin(args).sort((a, b) => {
    const area = (id: typeof a.id) => {
      const r = args.droppableRects.get(id);
      return r ? r.width * r.height : Infinity;
    };
    return area(a.id) - area(b.id);
  });

/** What the open note's pane lets the tree do before it moves or deletes the note. */
type PaneHandle = { flush: () => Promise<boolean>; discard: () => void };

/** Hanz's vault: the folder tree, search, and one note open in the editor. */
export function NotesView({
  api,
  path,
  onOpen,
  live,
  extra,
}: {
  api: Api;
  path: string | null;
  onOpen: (path: string | null) => void;
  live: number;
  extra: ReactNode;
}) {
  const list = useResource((signal) => api.notes(signal), { key: "notes", on: live });
  const notes = list.data;
  const [error, setError] = useState<string | null>(null);
  const [q, setQ] = useState("");
  const hits = useSearch((q, signal) => api.searchNotes(q, signal), q, [] as Hit[]);
  const [sort, setSort] = useStored<Sort>("notes-sort", "name", (v) => SORTS.some((s) => s.id === v));
  const [folders, setFolders] = useStored<string[]>(OPEN, [], Array.isArray);
  const openFolders = useMemo(() => new Set(folders), [folders]);
  const setOpenFolders = (f: (s: Set<string>) => Set<string>) =>
    setFolders((list) => {
      const before = new Set(list);
      const after = f(before);
      return after === before ? list : [...after];
    });
  const reveal = (p: string) =>
    setOpenFolders((s) => {
      const parts = p.split("/");
      const next = new Set(s);
      parts.forEach((_p, i) => i > 0 && next.add(parts.slice(0, i).join("/")));
      return next.size === s.size ? s : next;
    });
  useEffect(() => {
    if (path) reveal(path);
  }, [path]);

  // Back and forward through the notes opened here, like a browser.
  const [hist, setHist] = useState<{ list: string[]; at: number }>(() => ({ list: path ? [path] : [], at: path ? 0 : -1 }));
  const stepping = useRef(false);
  useEffect(() => {
    if (!path) return;
    if (stepping.current) return void (stepping.current = false);
    setHist((h) => (h.list[h.at] === path ? h : { list: [...h.list.slice(0, h.at + 1), path].slice(-100), at: Math.min(h.at + 1, 99) }));
  }, [path]);
  const exists = (p: string) => !notes || notes.some((n) => n.path === p);
  const stepTo = (dir: -1 | 1) => {
    for (let i = hist.at + dir; i >= 0 && i < hist.list.length; i += dir) {
      if (!exists(hist.list[i]!) || hist.list[i] === path) continue;
      stepping.current = true;
      setHist((h) => ({ ...h, at: i }));
      return onOpen(hist.list[i]!);
    }
  };
  const canStep = (dir: -1 | 1) => {
    for (let i = hist.at + dir; i >= 0 && i < hist.list.length; i += dir) if (exists(hist.list[i]!) && hist.list[i] !== path) return true;
    return false;
  };
  useHotkey("mod+[", () => stepTo(-1));
  useHotkey("mod+]", () => stepTo(1));

  const tree = useMemo(() => build(notes ?? [], sort), [notes, sort]);
  const resolve = (name: string) => {
    const n = name.trim().toLowerCase().replace(/\.md$/, "");
    const all = notes ?? [];
    return all.find((x) => x.path.toLowerCase().replace(/\.md$/, "") === n) ?? all.find((x) => x.title.toLowerCase() === n.split("/").pop());
  };
  const here = path ? parent(path) : "inbox";
  const createAt = (p: string) => {
    setError(null);
    return list
      .act(
        () => api.saveNote(p, "", "", `# ${baseName(p)}\n\n`),
        (all) => [...all, { path: p, title: baseName(p), mtime: Date.now(), size: 0 }],
      )
      .then(
        () => (reveal(p), onOpen(p)),
        (e: unknown) => setError(toLoadError(e).message),
      );
  };
  const create = (dir = here) => createAt(freePath(notes ?? [], dir, "Untitled"));
  const toggle = (p: string) =>
    setOpenFolders((s) => {
      const next = new Set(s);
      if (next.has(p)) next.delete(p);
      else next.add(p);
      return next;
    });

  const pane = useRef<PaneHandle | null>(null);

  /** Moves or renames a note or folder; the open note saves first and follows it. */
  const relocate = async (item: Dragged, plan: { to: string } | { error: string } | null) => {
    if (!plan) return;
    if ("error" in plan) return setError(plan.error);
    const { to } = plan;
    const opened = path ? remap(path, item.path, to) : null;
    if (opened && pane.current && !(await pane.current.flush())) return setError("The open note isn't saved, so it wasn't moved.");
    setError(null);
    try {
      await list.act(
        () => api.moveNote(item.path, to),
        (all) => all.map((n) => (remap(n.path, item.path, to) ? { ...n, path: remap(n.path, item.path, to)!, title: baseName(remap(n.path, item.path, to)!) } : n)),
      );
    } catch (e) {
      return setError(toLoadError(e).message);
    }
    setOpenFolders((s) => {
      const next = new Set([...s].map((p) => remap(p, item.path, to) ?? p));
      parent(to)
        .split("/")
        .forEach((_p, i, a) => a[0] && next.add(a.slice(0, i + 1).join("/")));
      return next;
    });
    setHist((h) => ({ ...h, list: h.list.map((p) => remap(p, item.path, to) ?? p) }));
    if (opened) onOpen(opened);
  };

  const remove = async (item: Dragged) => {
    const inside = (notes ?? []).filter((n) => remap(n.path, item.path, item.path) !== null);
    const what = item.kind === "note" ? baseName(item.path) : `the folder ${baseName(item.path)} and its ${inside.length === 1 ? "note" : `${inside.length} notes`}`;
    if (!confirm(`Delete ${what}? nsync keeps its history.`)) return;
    if (path && remap(path, item.path, item.path)) {
      pane.current?.discard();
      onOpen(null);
    }
    setError(null);
    try {
      await list.act(
        async () => {
          for (const n of inside) await api.deleteNote(n.path);
        },
        (all) => all.filter((n) => !inside.includes(n)),
      );
    } catch (e) {
      setError(toLoadError(e).message);
    }
  };

  const copyLink = (n: Note) =>
    navigator.clipboard.writeText(`[[${linkTo(notes ?? [], n)}]]`).then(
      () => toast("Link copied"),
      () => setError("Couldn't copy the link."),
    );

  const [dragging, setDragging] = useState<Dragged | null>(null);
  const [over, setOver] = useState<string | null>(null);
  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 5 } }),
    useSensor(TouchSensor, { activationConstraint: { delay: 250, tolerance: 8 } }),
  );
  // Hovering a closed folder mid-drag opens it, so a note can go several levels deep in one drag.
  useEffect(() => {
    if (!dragging || !over || openFolders.has(over)) return;
    const t = setTimeout(() => setOpenFolders((s) => new Set(s).add(over)), 600);
    return () => clearTimeout(t);
  }, [dragging, over, openFolders]);
  const onDragEnd = (e: DragEndEvent) => {
    setDragging(null);
    setOver(null);
    const item = e.active.data.current as Dragged | undefined;
    if (item && e.over) void relocate(item, planMove(notes ?? [], item, String(e.over.id)));
  };
  const dropInto = dragging && over !== null && planMove(notes ?? [], dragging, over) ? over : null;

  const [renaming, setRenaming] = useState<string | null>(null);
  const [naming, setNaming] = useState<string | null>(null);
  const [menu, setMenu] = useState<{ x: number; y: number; item: Dragged } | null>(null);
  const [finder, setFinder] = useState<{ kind: "switch" } | { kind: "move"; item: Dragged } | null>(null);
  useHotkey("mod+o", () => setFinder({ kind: "switch" }));

  const newFolder = (dir: string, name: string) => {
    setNaming(null);
    const clean = name.trim();
    if (!clean) return;
    if (/[/\\]/.test(clean) || clean.startsWith(".")) return setError("A name can't have a slash or start with a dot.");
    const p = dir ? `${dir}/${clean}` : clean;
    if ((notes ?? []).some((n) => n.path.startsWith(`${p}/`) || n.path === p)) return setError(`${dir || "The top level"} already has a folder named ${clean}.`);
    // A folder lives as long as it holds a note, so a new one starts with one.
    void createAt(`${p}/Untitled.md`);
  };
  const startFolder = (dir: string) => {
    if (dir) setOpenFolders((s) => new Set(s).add(dir));
    setNaming(dir);
  };

  const switchItems = (q: string): FinderItem[] => {
    const all = notes ?? [];
    const found = q.trim() ? rank(all, q, (n) => n.path.replace(/\.md$/, "")) : [...all].sort((a, b) => b.mtime - a.mtime);
    const items: FinderItem[] = found.map((n) => ({
      key: n.path,
      icon: <FileText size={15} />,
      label: n.title,
      hint: parent(n.path) || undefined,
      run: () => onOpen(n.path),
    }));
    const name = q.trim().replace(/\.md$/i, "");
    if (name && !resolve(name) && !name.split("/").some((s) => !s || s.startsWith(".")))
      items.push({
        key: "create",
        icon: <NotePencil size={15} />,
        label: `Create ${baseName(name)}`,
        hint: name.includes("/") ? parent(name) : here || undefined,
        run: () => void createAt(name.includes("/") ? `${name}.md` : freePath(all, here, name)),
      });
    return items;
  };
  const moveItems = (item: Dragged) => (q: string): FinderItem[] => {
    const dirs = ["", ...allFolders(notes ?? [])].filter((d) => planMove(notes ?? [], item, d) !== null);
    return rank(dirs, q, (d) => d || "/").map((d) => ({
      key: d || "/",
      icon: d ? <Folder size={15} /> : <FolderSimple size={15} />,
      label: d || "Top level",
      run: () => void relocate(item, planMove(notes ?? [], item, d)),
    }));
  };

  const row = (item: Dragged, depth: number, content: ReactNode, onClick: () => void, on = false) =>
    renaming === item.path ? (
      <div className="tree-row on" style={{ paddingLeft: (item.kind === "folder" ? 8 : 22) + depth * 14 }}>
        {item.kind === "folder" ? <Folder size={14} /> : <FileText size={14} />}
        <InlineEdit
          className="tree-input"
          value={baseName(item.path)}
          onCommit={(v) => (setRenaming(null), void relocate(item, planRename(notes ?? [], item, v)))}
          onCancel={() => setRenaming(null)}
        />
      </div>
    ) : (
      <TreeItem
        item={item}
        className={`tree-row ${on ? "on" : ""} ${menu?.item.path === item.path ? "menu-on" : ""}`}
        style={{ paddingLeft: (item.kind === "folder" ? 8 : 22) + depth * 14 }}
        onClick={onClick}
        onContextMenu={(e) => (e.preventDefault(), setMenu({ x: e.clientX, y: e.clientY, item }))}
        onKeyDown={(e) => e.key === "F2" && (e.preventDefault(), setRenaming(item.path))}
      >
        {content}
      </TreeItem>
    );

  const naming_row = (dir: string, depth: number) =>
    naming === dir && (
      <div className="tree-row on" style={{ paddingLeft: 8 + depth * 14 }}>
        <Folder size={14} />
        <InlineEdit className="tree-input" placeholder="Folder name" onCommit={(v) => newFolder(dir, v)} onCancel={() => setNaming(null)} />
      </div>
    );

  const folder = (t: Tree, depth: number): ReactNode => (
    <>
      {naming_row(t.path, depth)}
      {t.folders.map((f) => (
        <FolderNode key={f.path} path={f.path} target={dropInto === f.path}>
          {row(
            { kind: "folder", path: f.path },
            depth,
            <>
              {openFolders.has(f.path) ? <CaretDown size={10} weight="bold" className="tree-caret" /> : <CaretRight size={10} weight="bold" className="tree-caret" />}
              <Folder size={14} />
              <span>{f.name}</span>
            </>,
            () => toggle(f.path),
          )}
          {openFolders.has(f.path) && folder(f, depth + 1)}
        </FolderNode>
      ))}
      {t.notes.map((n) => (
        <div key={n.path}>
          {row(
            { kind: "note", path: n.path },
            depth,
            <>
              <FileText size={14} />
              <span>{n.title}</span>
            </>,
            () => onOpen(n.path),
            n.path === path,
          )}
        </div>
      ))}
    </>
  );

  const menuNote = menu?.item.kind === "note" ? (notes ?? []).find((n) => n.path === menu.item.path) : undefined;
  const menuDir = menu ? (menu.item.kind === "folder" ? menu.item.path : parent(menu.item.path)) : "";

  return (
    <section className={`notes ${path ? "open" : ""}`}>
      <div className="notes-list">
        <Resizer name="notes" edge="right" min={200} max={480} />
        <header className="view-head">
          <h1 className="view-title">Notes</h1>
          <span className="grow" />
          <IconButton label="New note" onClick={() => void create()}>
            <NotePencil size={15} />
          </IconButton>
          <IconButton label="New folder" onClick={() => startFolder(path ? parent(path) : "")}>
            <FolderPlus size={15} />
          </IconButton>
          <Menu
            align="end"
            button={(_o, toggle) => (
              <IconButton label="Sort" onClick={toggle}>
                <SortAscending size={15} />
              </IconButton>
            )}
          >
            {(close) => SORTS.map((s) => <MenuItem key={s.id} label={s.label} checked={sort === s.id} onClick={() => (setSort(s.id), close())} />)}
          </Menu>
          <IconButton label="Collapse all" onClick={() => setFolders([])} disabled={!folders.length}>
            <ArrowsInLineVertical size={15} />
          </IconButton>
          {extra}
        </header>
        <label className="search notes-search">
          <MagnifyingGlass size={14} />
          <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search notes" onKeyDown={(e) => e.key === "Escape" && setQ("")} />
          {q && (
            <IconButton label="Clear" className="small" onClick={() => setQ("")}>
              <X size={12} />
            </IconButton>
          )}
        </label>
        <div className="tree">
          {(error ?? (list.error?.kind === "failed" ? list.error.message : null)) && <p className="list-empty">{error ?? list.error?.message}</p>}
          {hits ? (
            hits.map((h) => (
              <button key={`${h.path}:${h.line}`} className={`tree-row hit ${h.path === path ? "on" : ""}`} onClick={() => onOpen(h.path)}>
                <FileText size={14} />
                <span className="hit-text">
                  <span>{baseName(h.path)}</span>
                  {h.line > 0 && <span className="hit-line">{h.text}</span>}
                </span>
              </button>
            ))
          ) : (
            <DndContext
              sensors={sensors}
              collisionDetection={innermost}
              onDragStart={(e) => (setMenu(null), setDragging((e.active.data.current as Dragged | undefined) ?? null))}
              onDragOver={(e) => setOver(e.over ? String(e.over.id) : null)}
              onDragEnd={onDragEnd}
              onDragCancel={() => (setDragging(null), setOver(null))}
            >
              <FolderNode
                path=""
                target={dropInto === ""}
                className="tree-root"
                onContextMenu={(e) => e.target === e.currentTarget && (e.preventDefault(), setMenu({ x: e.clientX, y: e.clientY, item: { kind: "folder", path: "" } }))}
              >
                {folder(tree, 0)}
              </FolderNode>
              <DragOverlay dropAnimation={null}>
                {dragging && (
                  <div className="tree-row drag-ghost">
                    {dragging.kind === "folder" ? <Folder size={14} /> : <FileText size={14} />}
                    <span>{baseName(dragging.path)}</span>
                  </div>
                )}
              </DragOverlay>
            </DndContext>
          )}
          {hits && !hits.length && <p className="list-empty">No matches</p>}
        </div>
      </div>
      {menu && (
        <ContextMenu x={menu.x} y={menu.y} onClose={() => setMenu(null)}>
          {(close) => (
            <>
              <MenuItem icon={<NotePencil size={14} />} label="New note" onClick={() => (close(), void create(menuDir))} />
              <MenuItem icon={<FolderPlus size={14} />} label="New folder" onClick={() => (close(), startFolder(menuDir))} />
              {menu.item.path && (
                <>
                  <div className="menu-sep" />
                  {menuNote && <MenuItem icon={<Copy size={14} />} label="Copy link" onClick={() => (close(), void copyLink(menuNote))} />}
                  <MenuItem icon={<PencilSimple size={14} />} label="Rename" hint="F2" onClick={() => (close(), setRenaming(menu.item.path))} />
                  <MenuItem icon={<FolderSimple size={14} />} label="Move to…" onClick={() => (close(), setFinder({ kind: "move", item: menu.item }))} />
                  <MenuItem icon={<Trash size={14} />} label="Delete" onClick={() => (close(), void remove(menu.item))} />
                </>
              )}
            </>
          )}
        </ContextMenu>
      )}
      {finder && (
        <Finder
          placeholder={finder.kind === "switch" ? "Find or create a note" : `Move ${baseName(finder.item.path)} to…`}
          items={finder.kind === "switch" ? switchItems : moveItems(finder.item)}
          onClose={() => setFinder(null)}
        />
      )}
      {path ? (
        <NotePane
          key={path}
          api={api}
          path={path}
          live={live}
          onClose={() => onOpen(null)}
          onOpen={onOpen}
          linkTargets={() => (notes ?? []).map((n) => ({ name: linkTo(notes ?? [], n), detail: parent(n.path), mtime: n.mtime }))}
          resolve={(n) => resolve(n)?.path}
          onCreateLink={(name) => {
            const clean = name.trim().replace(/\.md$/i, "");
            if (!clean || clean.split("/").some((s) => !s || s.startsWith("."))) return;
            void createAt(clean.includes("/") ? `${clean}.md` : freePath(notes ?? [], path.includes("/") ? parent(path) : "", clean));
          }}
          onRename={(name) => void relocate({ kind: "note", path }, planRename(notes ?? [], { kind: "note", path }, name))}
          onMoveTo={() => setFinder({ kind: "move", item: { kind: "note", path } })}
          onDelete={() => void remove({ kind: "note", path })}
          onCopyLink={() => {
            const n = (notes ?? []).find((x) => x.path === path);
            if (n) void copyLink(n);
          }}
          nav={{ back: canStep(-1), forward: canStep(1), go: stepTo }}
          handle={pane}
          vault={notes}
        />
      ) : (
        <div className="note-pane empty" />
      )}
    </section>
  );
}

/** A menu that opens where the pointer is, for right-click. */
function ContextMenu({ x, y, onClose, children }: { x: number; y: number; onClose: () => void; children: (close: () => void) => ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  const [at, setAt] = useState({ x, y });
  useDismiss(ref, onClose, true);
  useEffect(() => {
    const r = ref.current?.getBoundingClientRect();
    if (!r) return;
    setAt({ x: Math.max(4, Math.min(x, innerWidth - r.width - 4)), y: Math.max(4, Math.min(y, innerHeight - r.height - 4)) });
    ref.current?.querySelector<HTMLElement>(".menu-item")?.focus();
  }, [x, y]);
  return (
    <div ref={ref} className="menu context-menu" role="menu" style={{ left: at.x, top: at.y }}>
      {children(onClose)}
    </div>
  );
}

/** A folder and everything shown under it, as one drop target. */
function FolderNode({
  path,
  target,
  className = "",
  onContextMenu,
  children,
}: {
  path: string;
  target: boolean;
  className?: string;
  onContextMenu?: (e: React.MouseEvent<HTMLDivElement>) => void;
  children: ReactNode;
}) {
  const { setNodeRef } = useDroppable({ id: path });
  return (
    <div ref={setNodeRef} className={`tree-folder ${className} ${target ? "drop-target" : ""}`} onContextMenu={onContextMenu}>
      {children}
    </div>
  );
}

function TreeItem({
  item,
  className,
  style,
  onClick,
  onContextMenu,
  onKeyDown,
  children,
}: {
  item: Dragged;
  className: string;
  style: CSSProperties;
  onClick: () => void;
  onContextMenu: (e: React.MouseEvent<HTMLButtonElement>) => void;
  onKeyDown: (e: React.KeyboardEvent<HTMLButtonElement>) => void;
  children: ReactNode;
}) {
  const { setNodeRef, listeners, attributes, isDragging } = useDraggable({ id: `${item.kind}:${item.path}`, data: item });
  return (
    <button
      ref={setNodeRef}
      {...attributes}
      {...listeners}
      className={`${className} ${isDragging ? "is-dragging" : ""}`}
      style={style}
      onClick={onClick}
      onContextMenu={onContextMenu}
      onKeyDown={(e) => (onKeyDown(e), listeners?.onKeyDown?.(e))}
      data-path={item.path}
    >
      {children}
    </button>
  );
}

type SaveState = "saved" | "saving" | "unsaved" | "merged" | "error";

function NotePane({
  api,
  path,
  live,
  onClose,
  onOpen,
  linkTargets,
  resolve,
  onCreateLink,
  onRename,
  onMoveTo,
  onDelete,
  onCopyLink,
  nav,
  handle,
  vault,
}: {
  api: Api;
  path: string;
  live: number;
  onClose: () => void;
  onOpen: (p: string | null) => void;
  linkTargets: () => LinkTarget[];
  resolve: (name: string) => string | undefined;
  /** a link to a note that doesn't exist yet makes it, as in Obsidian */
  onCreateLink: (name: string) => void;
  onRename: (name: string) => void;
  onMoveTo: () => void;
  onDelete: () => void;
  onCopyLink: () => void;
  nav: { back: boolean; forward: boolean; go: (dir: -1 | 1) => void };
  /** lets the tree save this note before it moves it, or drop unsaved typing before it deletes it */
  handle: MutableRefObject<PaneHandle | null>;
  /** the note list; a new one redraws which links resolve */
  vault: unknown;
}) {
  const [file, setFile] = useState<NoteFile | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [state, setState] = useState<SaveState>("saved");
  const [links, setLinks] = useState<Hit[]>([]);
  const [renaming, setRenaming] = useState(false);
  const [mode, setMode] = useStored<"edit" | "read">("note-mode", "edit", (v) => v === "edit" || v === "read");
  const [, setRev] = useState(0);
  const view = useRef<EditorView | null>(null);
  const base = useRef({ text: "", version: "" });
  const pending = useRef<string | null>(null);
  const failed = useRef(false);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const saving = useRef<Promise<void> | null>(null);

  useEffect(() => {
    const ctl = new AbortController();
    api.note(path, ctl.signal).then(
      (f) => {
        if (ctl.signal.aborted) return;
        base.current = { text: f.text, version: f.version };
        setFile(f);
      },
      (e: unknown) => {
        if (ctl.signal.aborted) return;
        setError(toLoadError(e).message);
      },
    );
    api.backlinks(path, ctl.signal).then(
      (b) => !ctl.signal.aborted && setLinks(b),
      () => !ctl.signal.aborted && setLinks([]),
    );
    return () => ctl.abort();
  }, [api, path]);

  // One save at a time. flush resolves once nothing typed before the call is left unsaved,
  // so a rename or close after it can't race a save to the old path. Failed saves stay in
  // error state until the next edit, Cmd+S, reconnect, or explicit Retry (no 600ms storm).
  const flush = useCallback(async (): Promise<void> => {
    while (saving.current) await saving.current;
    if (pending.current === null) return;
    const text = pending.current;
    pending.current = null;
    failed.current = false;
    setState("saving");
    let ok = false;
    const done = (async () => {
      try {
        const s = await api.saveNote(path, base.current.text, base.current.version, text);
        base.current = { text: s.text, version: s.version };
        if (s.text !== text && view.current && pending.current === null) replaceText(view.current, s.text);
        setState(pending.current !== null ? "unsaved" : s.merged ? "merged" : "saved");
        setError(null);
        ok = true;
      } catch (e) {
        pending.current ??= text;
        failed.current = true;
        setState("error");
        setError(toLoadError(e).message);
      }
    })();
    saving.current = done;
    await done;
    saving.current = null;
    if (ok && pending.current !== null) {
      clearTimeout(timer.current);
      timer.current = setTimeout(() => void flush(), 600);
    }
  }, [api, path]);

  useEffect(() => {
    const onOnline = () => {
      if (failed.current && pending.current !== null) void flush();
    };
    window.addEventListener("online", onOnline);
    return () => window.removeEventListener("online", onOnline);
  }, [flush]);

  useEffect(() => {
    const h: PaneHandle = {
      flush: async () => {
        clearTimeout(timer.current);
        await flush();
        return pending.current === null;
      },
      discard: () => {
        clearTimeout(timer.current);
        pending.current = null;
      },
    };
    handle.current = h;
    return () => {
      if (handle.current === h) handle.current = null;
    };
  }, [flush, handle]);

  useEffect(() => {
    if (view.current) refreshLinks(view.current);
  }, [vault]);

  useHotkey("mod+e", () => setMode((m) => (m === "edit" ? "read" : "edit")));
  useHotkey("mod+s", () => {
    clearTimeout(timer.current);
    void flush();
  });
  useEffect(
    () => () => {
      clearTimeout(timer.current);
      void flush();
    },
    [flush],
  );

  useEffect(() => {
    if (!file || live === 0 || pending.current !== null || saving.current) return;
    api.note(path).then(
      (f) => {
        if (f.version === base.current.version || pending.current !== null || saving.current) return;
        base.current = { text: f.text, version: f.version };
        if (view.current) replaceText(view.current, f.text);
        setRev((n) => n + 1);
      },
      () => {},
    );
  }, [api, path, live, file]);

  const onChange = (text: string) => {
    pending.current = text;
    failed.current = false;
    setState("unsaved");
    clearTimeout(timer.current);
    timer.current = setTimeout(() => void flush(), 800);
  };
  const rename = (to: string) => {
    setRenaming(false);
    onRename(to);
  };

  const openLink = (link: string) => {
    const name = link.split("#")[0]!;
    if (!name.trim()) return;
    const to = resolve(name);
    if (to) onOpen(to);
    else onCreateLink(name);
  };
  const toggleTask = (line: number) => {
    const v = view.current;
    if (!v || line > v.state.doc.lines) return;
    const l = v.state.doc.line(line);
    const m = /^(\s*(?:[-*+]|\d+[.)])\s+\[)([ xX])\]/.exec(l.text);
    if (!m) return;
    const at = l.from + m[1]!.length;
    v.dispatch({ changes: { from: at, to: at + 1, insert: m[2] === " " ? "x" : " " } });
    setRev((n) => n + 1);
  };
  const crumbs = path.replace(/\.md$/, "").split("/");
  const words: Record<SaveState, string> = { saved: "Saved", saving: "Saving…", unsaved: "Edited", merged: "Merged with changes from another device", error: "Not saved" };

  return (
    <div className="note-pane">
      <header className="view-head note-head">
        <IconButton label="Notes" className="mobile-only" onClick={onClose}>
          <CaretLeft size={16} />
        </IconButton>
        <span className="note-nav hide-sm">
          <IconButton label="Back (⌘[)" className="small" disabled={!nav.back} onClick={() => nav.go(-1)}>
            <ArrowLeft size={14} />
          </IconButton>
          <IconButton label="Forward (⌘])" className="small" disabled={!nav.forward} onClick={() => nav.go(1)}>
            <ArrowRight size={14} />
          </IconButton>
        </span>
        <span className="crumbs">
          {crumbs.slice(0, -1).map((c, i) => (
            <span key={i} className="crumb-part">
              {c}
              <CaretRight size={10} className="crumb-sep" />
            </span>
          ))}
          {renaming ? (
            <InlineEdit className="crumb-input" value={crumbs.at(-1)} onCommit={rename} onCancel={() => setRenaming(false)} />
          ) : (
            <span className="crumb-name" onDoubleClick={() => setRenaming(true)}>
              {crumbs.at(-1)}
            </span>
          )}
        </span>
        <span className="grow" />
        <span className={`save-state ${state}`}>{words[state]}</span>
        {state === "error" && (
          <button
            type="button"
            className="btn btn-secondary small save-retry"
            onClick={() => {
              clearTimeout(timer.current);
              void flush();
            }}
          >
            Retry
          </button>
        )}
        <IconButton label={mode === "edit" ? "Read (⌘E)" : "Edit (⌘E)"} onClick={() => setMode(mode === "edit" ? "read" : "edit")}>
          {mode === "edit" ? <BookOpen size={15} /> : <PencilSimple size={15} />}
        </IconButton>
        <Menu
          align="end"
          button={(_o, toggle) => (
            <IconButton label="Note actions" onClick={toggle}>
              <DotsThree size={16} weight="bold" />
            </IconButton>
          )}
        >
          {(close) => (
            <>
              <MenuItem icon={<PencilSimple size={14} />} label="Rename" onClick={() => (setRenaming(true), close())} />
              <MenuItem icon={<FolderSimple size={14} />} label="Move to…" onClick={() => (close(), onMoveTo())} />
              <MenuItem icon={<Copy size={14} />} label="Copy link" onClick={() => (close(), onCopyLink())} />
              <MenuItem icon={<Trash size={14} />} label="Delete" onClick={() => (close(), onDelete())} />
            </>
          )}
        </Menu>
      </header>
      <div className="note-scroll">
        <div className="doc">
          <ErrorBanner error={error} />
          {file && mode === "read" && <Rendered text={view.current?.state.doc.toString() ?? file.text} onLink={openLink} onToggle={toggleTask} exists={(n) => !!resolve(n.split("#")[0]!)} />}
          {file && (
            <div hidden={mode === "read"}>
              <Editor
                text={file.text}
                onChange={onChange}
                bind={(v) => (view.current = v)}
                onLink={openLink}
                targets={linkTargets}
                exists={(n) => !!resolve(n)}
              />
            </div>
          )}
          {links.length > 0 && (
            <section className="backlinks">
              <div className="backlinks-head">Linked from</div>
              {links.map((h) => (
                <button key={`${h.path}:${h.line}`} className="backlink" onClick={() => onOpen(h.path)}>
                  <span className="backlink-name">{h.path.split("/").pop()!.replace(/\.md$/, "")}</span>
                  <span className="backlink-text">{h.text}</span>
                </button>
              ))}
            </section>
          )}
        </div>
      </div>
    </div>
  );
}

const WIKI = /\[\[([^\]|]+)(?:\|([^\]]+))?\]\]/g;

/** The note as a reader sees it: no frontmatter, and wikilinks open the note they name. */
function Rendered({
  text,
  onLink,
  onToggle,
  exists,
}: {
  text: string;
  onLink: (name: string) => void;
  onToggle: (line: number) => void;
  exists: (name: string) => boolean;
}) {
  const front = /^---\n[\s\S]*?\n---\n?/.exec(text)?.[0] ?? "";
  const skip = front.split("\n").length - 1;
  const body = text
    .slice(front.length)
    .replace(/[ \t]\^[\w-]+$/gm, "")
    .replace(/\[([\w-]+)::\s*([^\]]*)\]/g, (_m, k: string, v: string) => `[${k}: ${v.trim()}](#meta)`)
    .replace(WIKI, (_m, to: string, label?: string) => `[${label ?? to}](#note=${encodeURIComponent(to.trim())})`);
  return (
    <div className="md note-md">
      <Markdown
        remarkPlugins={[remarkGfm]}
        components={{
          a: ({ node: _n, href = "", ...p }) =>
            href === "#meta" ? (
              <span className="note-meta">{p.children}</span>
            ) : href.startsWith("#note=") ? (
              <a
                {...p}
                href={href}
                className={exists(decodeURIComponent(href.slice(6))) ? undefined : "missing"}
                onClick={(e) => (e.preventDefault(), onLink(decodeURIComponent(href.slice(6))))}
              />
            ) : (
              <a {...p} href={href} target="_blank" rel="noreferrer" />
            ),
          input: ({ checked }) => (
            <span className="note-task" role="checkbox" aria-checked={!!checked} aria-label={checked ? "Done" : "Not done"}>
              {checked ? (
                <svg width="14" height="14" viewBox="0 0 14 14">
                  <path fill="var(--indigo)" fillRule="evenodd" d="M7 0a7 7 0 1 0 0 14A7 7 0 0 0 7 0Zm4.1 5.1a.85.85 0 0 0-1.2-1.2L5.5 8.3 4.1 6.9a.85.85 0 0 0-1.2 1.2l2 2c.33.33.87.33 1.2 0l5-5Z" />
                </svg>
              ) : (
                <svg width="14" height="14" viewBox="0 0 14 14">
                  <circle cx="7" cy="7" r="6" fill="none" stroke="var(--text-3)" strokeWidth="1.5" />
                </svg>
              )}
            </span>
          ),
          li: ({ node, ...p }) => (
            <li
              {...p}
              onClick={(e) => {
                const line = node?.position?.start.line;
                if (!line || !(e.target instanceof Element) || !e.target.closest(".note-task")) return;
                e.stopPropagation();
                onToggle(skip + line);
              }}
            />
          ),
        }}
      >
        {body}
      </Markdown>
    </div>
  );
}
