import type { Note } from "./api.ts";

/** What a drag in the tree carries: a note's path, or a folder's. */
export type Dragged = { kind: "note" | "folder"; path: string };

const parent = (p: string) => (p.includes("/") ? p.slice(0, p.lastIndexOf("/")) : "");

/** Where `item` lands when dropped into folder `dir` ("" is the vault root), or why it can't. Null means nothing to do. */
export function planMove(notes: Note[], item: Dragged, dir: string): { to: string } | { error: string } | null {
  if (parent(item.path) === dir) return null;
  if (item.kind === "folder" && (dir === item.path || dir.startsWith(`${item.path}/`))) return null;
  const to = dir ? `${dir}/${item.path.split("/").pop()}` : item.path.split("/").pop()!;
  const taken = notes.some((n) => n.path === to || n.path.startsWith(`${to}/`));
  if (taken)
    return {
      error: `${dir || "The top level"} already has ${item.kind === "note" ? "a note" : "a folder"} named ${to.split("/").pop()!.replace(/\.md$/, "")}.`,
    };
  return { to };
}

/** Rewrites a path under `from` to sit under `to`, for a note or a whole folder moved. */
export function remap(p: string, from: string, to: string): string | null {
  if (p === from) return to;
  if (p.startsWith(`${from}/`)) return to + p.slice(from.length);
  return null;
}
