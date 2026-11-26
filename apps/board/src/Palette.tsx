import { CheckCircle, FileText, FolderSimple, MagnifyingGlass, NotePencil, Plus } from "@phosphor-icons/react";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { Api, Hit, Task } from "./api.ts";
import { ICONS, TITLES, type View } from "./Shell.tsx";
import { useEscape, useResource, useSearch } from "./hooks.ts";
import { StatusIcon } from "./ui.tsx";

type Item = { key: string; icon: ReactNode; label: string; hint?: string; run: () => void };

/** ⌘K: go anywhere, open a project, task or note, start a task, add a to-do. */
export function Palette({
  api,
  tasks,
  onClose,
  onGo,
  onOpenTask,
  onOpenNote,
  onOpenProject,
  onNewTask,
  viewOk,
}: {
  viewOk: (v: View) => boolean;
  api: Api;
  tasks: Task[];
  onClose: () => void;
  onGo: (v: View) => void;
  onOpenTask: (id: number) => void;
  onOpenNote: (path: string) => void;
  onOpenProject: (repo: string) => void;
  onNewTask: (goal: string) => void;
}) {
  const [q, setQ] = useState("");
  const [at, setAt] = useState(0);
  const hits = (useSearch((q, signal) => api.searchNotes(q, signal), q, [] as Hit[], 120) ?? []).slice(0, 8);
  const projects = useResource((signal) => api.projects(signal), { key: "projects" }).data ?? [];
  const [note, setNote] = useState<string | null>(null);
  const list = useRef<HTMLDivElement>(null);
  useEscape(onClose);


  const items = useMemo<Item[]>(() => {
    const s = q.trim().toLowerCase();
    const out: Item[] = [];
    if (s) {
      out.push({ key: "new-task", icon: <NotePencil size={15} />, label: `New task: ${q.trim()}`, run: () => onNewTask(q.trim()) });
      out.push({
        key: "add-todo",
        icon: <Plus size={15} />,
        label: `Add to-do: ${q.trim()}`,
        run: () =>
          void api.addTodo(q.trim()).then(
            () => (setNote("Added to your to-do list"), setQ("")),
            (e: Error) => setNote(e.message),
          ),
      });
    }
    for (const v of (Object.keys(TITLES) as View[]).filter(viewOk)) {
      if (!s || TITLES[v].toLowerCase().includes(s)) out.push({ key: `go-${v}`, icon: ICONS[v](15), label: `Go to ${TITLES[v]}`, run: () => onGo(v) });
    }
    const words = s.split(/\s+/).filter(Boolean);
    const matchingProjects = words.length
      ? projects.filter((p) => words.every((w) => `${p.full_name} ${p.description}`.toLowerCase().includes(w))).slice(0, 6)
      : projects.filter((p) => p.pinned).slice(0, 4);
    for (const p of matchingProjects) {
      out.push({
        key: `proj-${p.full_name}`,
        icon: <FolderSimple size={15} />,
        label: p.name,
        hint: p.open_prs.length ? `${p.open_prs.length} PR${p.open_prs.length === 1 ? "" : "s"}` : p.full_name,
        run: () => onOpenProject(p.full_name),
      });
    }
    const found = words.length
      ? tasks.filter((t) => words.every((w) => `#${t.id} ${t.title ?? ""} ${t.goal} ${t.repo ?? ""}`.toLowerCase().includes(w))).slice(0, 8)
      : tasks.filter((t) => t.status === "blocked" || t.status === "running").slice(0, 6);
    for (const t of found)
      out.push({ key: `task-${t.id}`, icon: <StatusIcon status={t.status} />, label: t.title ?? t.goal, hint: `#${t.id}`, run: () => onOpenTask(t.id) });
    const seen = new Set<string>();
    for (const h of hits) {
      if (seen.has(h.path)) continue;
      seen.add(h.path);
      out.push({ key: `note-${h.path}`, icon: <FileText size={15} />, label: h.path.split("/").pop()!.replace(/\.md$/, ""), hint: h.line ? h.text : h.path, run: () => onOpenNote(h.path) });
    }
    return out;
  }, [q, tasks, hits, projects, api, onGo, onOpenTask, onOpenNote, onOpenProject, onNewTask, viewOk]);

  useEffect(() => setAt(0), [q]);
  useEffect(() => {
    list.current?.querySelector(".palette-item.on")?.scrollIntoView({ block: "nearest" });
  }, [at]);

  return (
    <>
      <div className="scrim" onClick={onClose} />
      <div className="palette" role="dialog" aria-label="Search">
        <label className="palette-input">
          <MagnifyingGlass size={16} />
          <input
            autoFocus
            value={q}
            placeholder="Search tasks and notes, or type a task or to-do"
            onChange={(e) => setQ(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown") (e.preventDefault(), setAt((a) => (items.length ? Math.min(items.length - 1, a + 1) : 0)));
              if (e.key === "ArrowUp") (e.preventDefault(), setAt((a) => Math.max(0, a - 1)));
              if (e.key === "Enter") (e.preventDefault(), items[at]?.run());
            }}
          />
        </label>
        <div className="palette-list" ref={list}>
          {note && (
            <div className="palette-note">
              <CheckCircle size={14} />
              {note}
            </div>
          )}
          {items.map((it, i) => (
            <button key={it.key} className={`palette-item ${i === at ? "on" : ""}`} onMouseMove={() => setAt(i)} onClick={it.run}>
              <span className="palette-icon">{it.icon}</span>
              <span className="palette-label">{it.label}</span>
              {it.hint && <span className="palette-hint">{it.hint}</span>}
            </button>
          ))}
        </div>
      </div>
    </>
  );
}
