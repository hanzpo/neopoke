import { DndContext, DragOverlay, MouseSensor, TouchSensor, pointerWithin, useDraggable, useDroppable, useSensor, useSensors, type CollisionDetection, type DragEndEvent } from "@dnd-kit/core";
import { BookOpen, CaretDown, CaretLeft, CaretRight, DotsThree, FileText, Folder, MagnifyingGlass, NotePencil, PencilSimple, Trash, X } from "@phosphor-icons/react";
import type { EditorView } from "@codemirror/view";
import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties, type MutableRefObject, type ReactNode } from "react";
import type { Api, Hit, Note, NoteFile } from "./api.ts";
import { planMove, remap, type Dragged } from "./noteMoves.ts";
import { Editor, replaceText } from "./Editor.tsx";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { toLoadError, useHotkey, useResource, useSearch, useStored } from "./hooks.ts";
import { ErrorBanner, IconButton, InlineEdit, Menu, MenuItem, Resizer } from "./ui.tsx";

type Tree = { name: string; path: string; notes: Note[]; folders: Tree[] };

function build(notes: Note[]): Tree {
  const root: Tree = { name: "", path: "", notes: [], folders: [] };
  for (const n of notes) {
    const parts = n.path.split("/");
    let at = root;
    for (const p of parts.slice(0, -1)) {
      let next = at.folders.find((f) => f.name === p);
      if (!next) at.folders.push((next = { name: p, path: at.path ? `${at.path}/${p}` : p, notes: [], folders: [] }));
      at = next;
    }
    at.notes.push(n);
  }
  const sort = (t: Tree) => {
    t.folders.sort((a, b) => a.name.localeCompare(b.name));
    t.notes.sort((a, b) => a.title.localeCompare(b.title));
    t.folders.forEach(sort);
  };
  sort(root);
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
  const list = useResource(() => api.notes(), { key: "notes", on: live });
  const notes = list.data;
  const load = list.refresh;
  const [error, setError] = useState<string | null>(null);
  const [q, setQ] = useState("");
  const hits = useSearch((q) => api.searchNotes(q), q, [] as Hit[]);
  const [folders, setFolders] = useStored<string[]>(OPEN, [], Array.isArray);
  const openFolders = useMemo(() => new Set(folders), [folders]);
  const setOpenFolders = (f: (s: Set<string>) => Set<string>) => setFolders((list) => {
    const before = new Set(list);
    const after = f(before);
    return after === before ? list : [...after];
  });
  useEffect(() => {
    if (!path) return;
    const parts = path.split("/").slice(0, -1);
    setOpenFolders((s) => {
      const next = new Set(s);
      parts.forEach((_p, i) => next.add(parts.slice(0, i + 1).join("/")));
      return next.size === s.size ? s : next;
    });
  }, [path]);

  const tree = useMemo(() => build(notes ?? []), [notes]);
  const resolve = (name: string) => {
    const n = name.trim().toLowerCase().replace(/\.md$/, "");
    const all = notes ?? [];
    return all.find((x) => x.path.toLowerCase().replace(/\.md$/, "") === n) ?? all.find((x) => x.title.toLowerCase() === n.split("/").pop());
  };
  const create = () => {
    const base = path?.includes("/") ? path.slice(0, path.lastIndexOf("/") + 1) : "inbox/";
    let name = `${base}Untitled.md`;
    for (let i = 2; notes?.some((n) => n.path === name); i++) name = `${base}Untitled ${i}.md`;
    api.saveNote(name, "", "", "# Untitled\n\n").then(
      () => (load(), onOpen(name)),
      (e: Error) => setError(e.message),
    );
  };
  const toggle = (p: string) =>
    setOpenFolders((s) => {
      const next = new Set(s);
      if (next.has(p)) next.delete(p);
      else next.add(p);
      return next;
    });

  const flushOpen = useRef<(() => Promise<boolean>) | null>(null);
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

  const move = async (item: Dragged, dir: string) => {
    const plan = planMove(notes ?? [], item, dir);
    if (!plan) return;
    if ("error" in plan) return setError(plan.error);
    const { to } = plan;
    const opened = path ? remap(path, item.path, to) : null;
    if (opened && flushOpen.current && !(await flushOpen.current())) return setError("The open note isn't saved, so it wasn't moved.");
    setError(null);
    try {
      await list.act(
        () => api.moveNote(item.path, to),
        (all) => all.map((n) => ({ ...n, path: remap(n.path, item.path, to) ?? n.path })),
      );
    } catch (e) {
      return setError(toLoadError(e).message);
    }
    setOpenFolders((s) => {
      const next = new Set([...s].map((p) => remap(p, item.path, to) ?? p));
      if (dir) next.add(dir);
      return next;
    });
    if (opened) onOpen(opened);
  };
  const onDragEnd = (e: DragEndEvent) => {
    setDragging(null);
    setOver(null);
    const item = e.active.data.current as Dragged | undefined;
    if (item && e.over) void move(item, String(e.over.id));
  };

  const dropInto = dragging && over !== null && planMove(notes ?? [], dragging, over) ? over : null;

  const folder = (t: Tree, depth: number): ReactNode => (
    <>
      {t.folders.map((f) => (
        <FolderNode key={f.path} path={f.path} target={dropInto === f.path}>
          <TreeItem item={{ kind: "folder", path: f.path }} className="tree-row" style={{ paddingLeft: 8 + depth * 14 }} onClick={() => toggle(f.path)}>
            {openFolders.has(f.path) ? <CaretDown size={10} weight="bold" className="tree-caret" /> : <CaretRight size={10} weight="bold" className="tree-caret" />}
            <Folder size={14} />
            <span>{f.name}</span>
          </TreeItem>
          {openFolders.has(f.path) && folder(f, depth + 1)}
        </FolderNode>
      ))}
      {t.notes.map((n) => (
        <TreeItem key={n.path} item={{ kind: "note", path: n.path }} className={`tree-row ${n.path === path ? "on" : ""}`} style={{ paddingLeft: 22 + depth * 14 }} onClick={() => onOpen(n.path)}>
          <FileText size={14} />
          <span>{n.title}</span>
        </TreeItem>
      ))}
    </>
  );

  return (
    <section className={`notes ${path ? "open" : ""}`}>
      <div className="notes-list">
        <Resizer name="notes" edge="right" min={200} max={480} />
        <header className="view-head">
          <h1 className="view-title">Notes</h1>
          <span className="grow" />
          <IconButton label="New note" onClick={create}>
            <NotePencil size={15} />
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
          {hits
            ? hits.map((h) => (
                <button key={`${h.path}:${h.line}`} className={`tree-row hit ${h.path === path ? "on" : ""}`} onClick={() => onOpen(h.path)}>
                  <FileText size={14} />
                  <span className="hit-text">
                    <span>{h.path.split("/").pop()!.replace(/\.md$/, "")}</span>
                    {h.line > 0 && <span className="hit-line">{h.text}</span>}
                  </span>
                </button>
              ))
            : (
              <DndContext
                sensors={sensors}
                collisionDetection={innermost}
                onDragStart={(e) => setDragging((e.active.data.current as Dragged | undefined) ?? null)}
                onDragOver={(e) => setOver(e.over ? String(e.over.id) : null)}
                onDragEnd={onDragEnd}
                onDragCancel={() => (setDragging(null), setOver(null))}
              >
                <FolderNode path="" target={dropInto === ""} className="tree-root">
                  {folder(tree, 0)}
                </FolderNode>
                <DragOverlay dropAnimation={null}>
                  {dragging && (
                    <div className="tree-row drag-ghost">
                      {dragging.kind === "folder" ? <Folder size={14} /> : <FileText size={14} />}
                      <span>{dragging.path.split("/").pop()!.replace(/\.md$/, "")}</span>
                    </div>
                  )}
                </DragOverlay>
              </DndContext>
            )}
          {hits && !hits.length && <p className="list-empty">No matches</p>}
        </div>
      </div>
      {path ? (
        <NotePane
          key={path}
          api={api}
          path={path}
          live={live}
          onBack={() => onOpen(null)}
          onOpen={onOpen}
          onChanged={load}
          resolve={(n) => resolve(n)?.path}
          flushRef={flushOpen}
        />
      ) : (
        <div className="note-pane empty" />
      )}
    </section>
  );
}

/** A folder and everything shown under it, as one drop target. */
function FolderNode({ path, target, className = "", children }: { path: string; target: boolean; className?: string; children: ReactNode }) {
  const { setNodeRef } = useDroppable({ id: path });
  return (
    <div ref={setNodeRef} className={`tree-folder ${className} ${target ? "drop-target" : ""}`}>
      {children}
    </div>
  );
}

function TreeItem({ item, className, style, onClick, children }: { item: Dragged; className: string; style: CSSProperties; onClick: () => void; children: ReactNode }) {
  const { setNodeRef, listeners, attributes, isDragging } = useDraggable({ id: `${item.kind}:${item.path}`, data: item });
  return (
    <button ref={setNodeRef} {...attributes} {...listeners} className={`${className} ${isDragging ? "is-dragging" : ""}`} style={style} onClick={onClick}>
      {children}
    </button>
  );
}

type SaveState = "saved" | "saving" | "unsaved" | "merged" | "error";

function NotePane({
  api,
  path,
  live,
  onBack,
  onOpen,
  onChanged,
  resolve,
  flushRef,
}: {
  api: Api;
  path: string;
  live: number;
  onBack: () => void;
  onOpen: (p: string | null) => void;
  onChanged: () => void;
  resolve: (name: string) => string | undefined;
  /** lets the tree save this note before it moves it */
  flushRef: MutableRefObject<(() => Promise<boolean>) | null>;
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
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const saving = useRef<Promise<void> | null>(null);

  useEffect(() => {
    api.note(path).then(
      (f) => {
        base.current = { text: f.text, version: f.version };
        setFile(f);
      },
      (e: Error) => setError(e.message),
    );
    api.backlinks(path).then(setLinks, () => setLinks([]));
  }, [api, path]);

  // One save at a time. flush resolves once nothing typed before the call is left unsaved,
  // so a rename or close after it can't race a save to the old path.
  const flush = useCallback(async (): Promise<void> => {
    while (saving.current) await saving.current;
    if (pending.current === null) return;
    const text = pending.current;
    pending.current = null;
    setState("saving");
    const done = (async () => {
      try {
        const s = await api.saveNote(path, base.current.text, base.current.version, text);
        base.current = { text: s.text, version: s.version };
        if (s.text !== text && view.current && pending.current === null) replaceText(view.current, s.text);
        setState(pending.current !== null ? "unsaved" : s.merged ? "merged" : "saved");
        setError(null);
      } catch (e) {
        pending.current ??= text;
        setState("error");
        setError(toLoadError(e).message);
      }
    })();
    saving.current = done;
    await done;
    saving.current = null;
    if (pending.current !== null) {
      clearTimeout(timer.current);
      timer.current = setTimeout(() => void flush(), 600);
    }
  }, [api, path]);

  useEffect(() => {
    const save = async () => {
      clearTimeout(timer.current);
      await flush();
      return pending.current === null;
    };
    flushRef.current = save;
    return () => {
      if (flushRef.current === save) flushRef.current = null;
    };
  }, [flush, flushRef]);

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
    setState("unsaved");
    clearTimeout(timer.current);
    timer.current = setTimeout(() => void flush(), 800);
  };
  const rename = (to: string) => {
    setRenaming(false);
    const name = to.trim().replace(/\.md$/, "");
    if (!name) return;
    const dir = path.includes("/") ? path.slice(0, path.lastIndexOf("/") + 1) : "";
    const next = `${dir}${name}.md`;
    if (next === path) return;
    void flush().then(() => {
      if (pending.current !== null) return setError("The note isn't saved, so it wasn't renamed.");
      api.moveNote(path, next).then(
        () => (onChanged(), onOpen(next)),
        (e: unknown) => setError(toLoadError(e).message),
      );
    });
  };
  const remove = () => {
    if (!confirm(`Delete ${path}? nsync keeps its history.`)) return;
    clearTimeout(timer.current);
    pending.current = null;
    api.deleteNote(path).then(
      () => (onChanged(), onOpen(null)),
      (e: Error) => setError(e.message),
    );
  };

  const openLink = (name: string) => {
    const to = resolve(name);
    if (to) onOpen(to);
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
        <IconButton label="Notes" className="mobile-only" onClick={onBack}>
          <CaretLeft size={16} />
        </IconButton>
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
              <MenuItem icon={<Trash size={14} />} label="Delete" onClick={() => (remove(), close())} />
            </>
          )}
        </Menu>
      </header>
      <div className="note-scroll">
        <div className="doc">
          <ErrorBanner error={error} />
          {file && mode === "read" && <Rendered text={view.current?.state.doc.toString() ?? file.text} onLink={openLink} onToggle={toggleTask} />}
          {file && (
            <div hidden={mode === "read"}>
              <Editor text={file.text} onChange={onChange} bind={(v) => (view.current = v)} onLink={openLink} />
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
function Rendered({ text, onLink, onToggle }: { text: string; onLink: (name: string) => void; onToggle: (line: number) => void }) {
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
              <a {...p} href={href} onClick={(e) => (e.preventDefault(), onLink(decodeURIComponent(href.slice(6))))} />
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
