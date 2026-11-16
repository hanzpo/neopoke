import { describe, expect, it } from "vitest";
import type { Note } from "./api.ts";
import { folders, freePath, linkTo, planMove, planRename, remap } from "./noteMoves.ts";

const vault = ["inbox/idea.md", "school/cs 241.md", "school/old/notes.md", "goals.md"].map((path): Note => ({
  path,
  title: path.split("/").pop()!.replace(/\.md$/, ""),
  mtime: 0,
  size: 0,
}));

describe("planMove", () => {
  it("moves a note into a folder", () => {
    expect(planMove(vault, { kind: "note", path: "inbox/idea.md" }, "school")).toEqual({ to: "school/idea.md" });
  });
  it("moves a note to the top level", () => {
    expect(planMove(vault, { kind: "note", path: "inbox/idea.md" }, "")).toEqual({ to: "idea.md" });
  });
  it("does nothing when the note is already there", () => {
    expect(planMove(vault, { kind: "note", path: "school/cs 241.md" }, "school")).toBeNull();
  });
  it("won't put a folder inside itself", () => {
    expect(planMove(vault, { kind: "folder", path: "school" }, "school")).toBeNull();
    expect(planMove(vault, { kind: "folder", path: "school" }, "school/old")).toBeNull();
  });
  it("moves a folder into another", () => {
    expect(planMove(vault, { kind: "folder", path: "school/old" }, "inbox")).toEqual({ to: "inbox/old" });
  });
  it("refuses to overwrite a note with the same name", () => {
    const v = [...vault, { path: "school/idea.md", title: "idea", mtime: 0, size: 0 }];
    expect(planMove(v, { kind: "note", path: "inbox/idea.md" }, "school")).toHaveProperty("error");
  });
  it("refuses to merge into a folder with the same name", () => {
    const v = [...vault, { path: "inbox/school/x.md", title: "x", mtime: 0, size: 0 }];
    expect(planMove(v, { kind: "folder", path: "inbox/school" }, "")).toHaveProperty("error");
  });
});

describe("remap", () => {
  it("follows a note or folder to its new place", () => {
    expect(remap("school/old/notes.md", "school/old", "inbox/old")).toBe("inbox/old/notes.md");
    expect(remap("school/cs 241.md", "school/cs 241.md", "cs 241.md")).toBe("cs 241.md");
    expect(remap("school/older/x.md", "school/old", "inbox/old")).toBeNull();
  });
});

describe("planRename", () => {
  it("keeps a note in its folder", () => {
    expect(planRename(vault, { kind: "note", path: "school/cs 241.md" }, "CS 241 notes")).toEqual({ to: "school/CS 241 notes.md" });
  });
  it("renames a folder", () => {
    expect(planRename(vault, { kind: "folder", path: "school/old" }, "archive")).toEqual({ to: "school/archive" });
  });
  it("refuses a slash", () => {
    expect(planRename(vault, { kind: "note", path: "goals.md" }, "a/b")).toHaveProperty("error");
  });
  it("refuses a name another note has", () => {
    expect(planRename(vault, { kind: "folder", path: "inbox" }, "school")).toHaveProperty("error");
  });
  it("allows a change of case only", () => {
    expect(planRename(vault, { kind: "note", path: "goals.md" }, "Goals")).toEqual({ to: "Goals.md" });
  });
});

describe("freePath and linkTo", () => {
  it("numbers a taken name", () => {
    const v = [...vault, { path: "inbox/Untitled.md", title: "Untitled", mtime: 0, size: 0 }];
    expect(freePath(v, "inbox", "Untitled")).toBe("inbox/Untitled 2.md");
    expect(freePath(v, "", "Untitled")).toBe("Untitled.md");
  });
  it("uses the path when two notes share a name", () => {
    const v = [...vault, { path: "inbox/goals.md", title: "goals", mtime: 0, size: 0 }];
    expect(linkTo(v, v.at(-1)!)).toBe("inbox/goals");
    expect(linkTo(vault, vault[3]!)).toBe("goals");
  });
  it("lists every folder", () => {
    expect(folders(vault)).toEqual(["inbox", "school", "school/old"]);
  });
});
