import type { Note } from "./api.ts";

/** A note's path or a folder's, as the tree shows them. */
export type Dragged = { kind: "note" | "folder"; path: string };

export const parent = (p: string) => (p.includes("/") ? p.slice(0, p.lastIndexOf("/")) : "");
export const baseName = (p: string) => p.split("/").pop()!.replace(/\.md$/, "");

/** Whether `item` can become `to`. Null means nothing to do. */
export function checkTarget(notes: Note[], item: Dragged, to: string): { to: string } | { error: string } | null {
  if (to === item.path) return null;
  if (item.kind === "folder" && to.startsWith(`${item.path}/`)) return null;
  const clash = notes.some((n) => n.path.toLowerCase() === to.toLowerCase() || n.path.startsWith(`${to}/`));
  if (clash && to.toLowerCase() !== item.path.toLowerCase())
    return { error: `${parent(to) || "The top level"} already has ${item.kind === "note" ? "a note" : "a folder"} named ${baseName(to)}.` };
  return { to };
}

/** Where `item` lands when dropped into folder `dir` ("" is the vault root), or why it can't. Null means nothing to do. */
export function planMove(notes: Note[], item: Dragged, dir: string): { to: string } | { error: string } | null {
  if (parent(item.path) === dir) return null;
  if (item.kind === "folder" && (dir === item.path || dir.startsWith(`${item.path}/`))) return null;
  const name = item.path.split("/").pop()!;
  return checkTarget(notes, item, dir ? `${dir}/${name}` : name);
}

/** Where `item` goes when renamed to `name` in its own folder. */
export function planRename(notes: Note[], item: Dragged, name: string): { to: string } | { error: string } | null {
  const clean = name.trim().replace(/\.md$/i, "");
  if (!clean) return null;
  if (/[/\\]/.test(clean) || clean.startsWith(".")) return { error: "A name can't have a slash or start with a dot." };
  const dir = parent(item.path);
  const file = item.kind === "note" ? `${clean}.md` : clean;
  return checkTarget(notes, item, dir ? `${dir}/${file}` : file);
}

/** Rewrites a path under `from` to sit under `to`, for a note or a whole folder moved. */
export function remap(p: string, from: string, to: string): string | null {
  if (p === from) return to;
  if (p.startsWith(`${from}/`)) return to + p.slice(from.length);
  return null;
}

/** A path for a new note `name` in `dir` that no note has yet: "Untitled", then "Untitled 2", ... */
export function freePath(notes: Note[], dir: string, name: string): string {
  const base = dir ? `${dir}/` : "";
  const taken = new Set(notes.map((n) => n.path.toLowerCase()));
  let p = `${base}${name}.md`;
  for (let i = 2; taken.has(p.toLowerCase()); i++) p = `${base}${name} ${i}.md`;
  return p;
}

/** The text that links to `note`: its name, or its path when another note shares the name. */
export function linkTo(notes: Note[], note: Note): string {
  const same = notes.filter((n) => n.title.toLowerCase() === note.title.toLowerCase()).length;
  return same > 1 ? note.path.replace(/\.md$/, "") : note.title;
}

/** Every folder in the vault, parents before children. */
export function folders(notes: Note[]): string[] {
  const out = new Set<string>();
  for (const n of notes) {
    const parts = n.path.split("/").slice(0, -1);
    parts.forEach((_p, i) => out.add(parts.slice(0, i + 1).join("/")));
  }
  return [...out].sort();
}
