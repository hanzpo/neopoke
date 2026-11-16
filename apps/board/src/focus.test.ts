// @vitest-environment jsdom
import { describe, expect, it } from "vitest";
import { clock, parse, pause, remaining, reset, setLength, setMode, settle, start, type Focus } from "./focus.ts";

const idle: Focus = { goal: "ship it", mode: "focus", minutes: { focus: 25, break: 5 }, run: { kind: "idle" } };

describe("focus timer", () => {
  it("counts down from a deadline", () => {
    const f = start(idle, 1000);
    expect(remaining(f, 1000)).toBe(25 * 60_000);
    expect(remaining(f, 61_000)).toBe(24 * 60_000);
    expect(remaining(f, 1e12)).toBe(0);
  });

  it("holds the time left while paused and resumes from it", () => {
    const paused = pause(start(idle, 0), 60_000);
    expect(remaining(paused, 10 ** 9)).toBe(24 * 60_000);
    const resumed = start(paused, 500_000);
    expect(remaining(resumed, 500_000)).toBe(24 * 60_000);
  });

  it("moves to a break once a session's deadline passes, then back to focus", () => {
    const f = start(idle, 0);
    expect(settle(f, 25 * 60_000 - 1)).toBe(f);
    const rest = settle(f, 25 * 60_000);
    expect(rest).toMatchObject({ mode: "break", run: { kind: "idle" } });
    expect(remaining(rest, 0)).toBe(5 * 60_000);
    expect(settle(start(rest, 0), Infinity)).toMatchObject({ mode: "focus", run: { kind: "idle" } });
    expect(settle(pause(f, 10), Infinity).run.kind).toBe("paused");
  });

  it("keeps a length for each mode and the goal through changes", () => {
    const f = setLength(setMode(setLength(reset(start(idle, 0)), 50), "break"), 10);
    expect(f).toEqual({ goal: "ship it", mode: "break", minutes: { focus: 50, break: 10 }, run: { kind: "idle" } });
    expect(setMode(start(f, 0), "focus").run.kind).toBe("idle");
  });

  it("reads what the first version stored", () => {
    expect(parse({ goal: "ship it", minutes: 50, run: { kind: "done" } })).toEqual({
      goal: "ship it",
      mode: "focus",
      minutes: { focus: 50, break: 5 },
      run: { kind: "idle" },
    });
    expect(parse(null).goal).toBe("");
  });

  it("rounds the clock up so the last second is not 0:00", () => {
    expect(clock(25 * 60_000)).toBe("25:00");
    expect(clock(59_001)).toBe("1:00");
    expect(clock(1)).toBe("0:01");
    expect(clock(0)).toBe("0:00");
  });
});
