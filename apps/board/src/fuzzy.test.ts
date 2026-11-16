import { describe, expect, it } from "vitest";
import { fuzzy, rank } from "./fuzzy.ts";

describe("fuzzy", () => {
  it("matches letters in order only", () => {
    expect(fuzzy("cs241", "areas/school/cs 241")).not.toBeNull();
    expect(fuzzy("142", "cs 241")).toBeNull();
  });
  it("ranks a word-start run over scattered letters", () => {
    expect(rank(["inbox/flights", "goals/fitness life"], "fli", (s) => s)[0]).toBe("inbox/flights");
  });
  it("keeps everything for an empty query", () => {
    expect(rank(["a", "b"], "", (s) => s)).toHaveLength(2);
  });
});
