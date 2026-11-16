// @vitest-environment jsdom
import { describe, expect, it } from "vitest";
import { clock, pause, remaining, reset, setLength, settle, start, type Focus } from "./focus.ts";

const idle: Focus = { goal: "ship it", minutes: 25, run: { kind: "idle" } };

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

  it("ends a running session only once its deadline passes", () => {
    const f = start(idle, 0);
    expect(settle(f, 25 * 60_000 - 1)).toBe(f);
    expect(settle(f, 25 * 60_000).run.kind).toBe("done");
    expect(settle(pause(f, 10), Infinity).run.kind).toBe("paused");
  });

  it("starts a full session again after one ends", () => {
    const done = settle(start(idle, 0), Infinity);
    expect(remaining(start(done, 0), 0)).toBe(25 * 60_000);
  });

  it("keeps the goal through reset and a length change", () => {
    const f = setLength(reset(start(idle, 0)), 50);
    expect(f).toEqual({ goal: "ship it", minutes: 50, run: { kind: "idle" } });
  });

  it("rounds the clock up so the last second is not 0:00", () => {
    expect(clock(25 * 60_000)).toBe("25:00");
    expect(clock(59_001)).toBe("1:00");
    expect(clock(1)).toBe("0:01");
    expect(clock(0)).toBe("0:00");
  });
});
