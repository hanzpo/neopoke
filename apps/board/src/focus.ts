import { useEffect, useState, useSyncExternalStore } from "react";

/** A focus session: one goal and a countdown, then a break. Kept per device, like
 *  prefs, and shared between this browser's tabs. The clock is a deadline, not a
 *  counter, so it keeps time while the tab sleeps or the page is closed. */
export type Mode = "focus" | "break";
export type Run = { kind: "idle" } | { kind: "running"; endsAt: number } | { kind: "paused"; left: number };
export type Focus = { goal: string; mode: Mode; minutes: Record<Mode, number>; run: Run };

export const LENGTHS: Record<Mode, number[]> = { focus: [15, 25, 50], break: [5, 10, 15] };
const KEY = "focus";
const DEFAULT: Focus = { goal: "", mode: "focus", minutes: { focus: 25, break: 5 }, run: { kind: "idle" } };

export const total = (f: Focus) => f.minutes[f.mode] * 60_000;

export function remaining(f: Focus, now: number): number {
  switch (f.run.kind) {
    case "idle":
      return total(f);
    case "running":
      return Math.max(0, f.run.endsAt - now);
    case "paused":
      return f.run.left;
  }
}

export function start(f: Focus, now: number): Focus {
  const left = f.run.kind === "paused" ? f.run.left : total(f);
  return { ...f, run: { kind: "running", endsAt: now + left } };
}

export function pause(f: Focus, now: number): Focus {
  return f.run.kind === "running" ? { ...f, run: { kind: "paused", left: remaining(f, now) } } : f;
}

export const reset = (f: Focus): Focus => ({ ...f, run: { kind: "idle" } });

export const setMode = (f: Focus, mode: Mode): Focus => (f.mode === mode ? f : { ...f, mode, run: { kind: "idle" } });

export const setLength = (f: Focus, minutes: number): Focus => ({
  ...f,
  minutes: { ...f.minutes, [f.mode]: minutes },
  run: { kind: "idle" },
});

/** A running timer whose deadline has passed hands over to the other mode: focus to a
 *  break, a break back to focus. */
export const settle = (f: Focus, now: number): Focus =>
  f.run.kind === "running" && now >= f.run.endsAt ? { ...f, mode: f.mode === "focus" ? "break" : "focus", run: { kind: "idle" } } : f;

/** 1500000 → "25:00". Rounds up, so the last second reads 0:01 and not 0:00. */
export function clock(ms: number): string {
  const s = Math.ceil(ms / 1000);
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

/** Reads what was stored, filling in what an older version didn't keep. */
export function parse(v: unknown): Focus {
  if (!v || typeof v !== "object") return DEFAULT;
  const o = v as Record<string, unknown>;
  const run = o.run as Run | undefined;
  const minutes = o.minutes;
  return {
    goal: typeof o.goal === "string" ? o.goal : "",
    mode: o.mode === "break" ? "break" : "focus",
    minutes:
      typeof minutes === "number"
        ? { ...DEFAULT.minutes, focus: minutes }
        : minutes && typeof minutes === "object"
          ? { ...DEFAULT.minutes, ...(minutes as Record<Mode, number>) }
          : DEFAULT.minutes,
    run: run && (run.kind === "running" || run.kind === "paused") ? run : { kind: "idle" },
  };
}

function read(): Focus {
  try {
    return parse(JSON.parse(localStorage.getItem(KEY) ?? "null"));
  } catch {
    return DEFAULT;
  }
}

let current: Focus = read();
const listeners = new Set<() => void>();

export function setFocus(change: (f: Focus) => Focus) {
  const next = change(current);
  if (next === current) return;
  current = next;
  try {
    localStorage.setItem(KEY, JSON.stringify(current));
  } catch {}
  listeners.forEach((l) => l());
}

addEventListener("storage", (e) => {
  if (e.key !== KEY) return;
  current = read();
  listeners.forEach((l) => l());
});

export function useFocus(): Focus {
  return useSyncExternalStore(
    (l) => (listeners.add(l), () => listeners.delete(l)),
    () => current,
  );
}

/** The current time, ticking while `on`. */
export function useNow(on: boolean, every = 250): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    setNow(Date.now());
    if (!on) return;
    const t = setInterval(() => setNow(Date.now()), every);
    return () => clearInterval(t);
  }, [on, every]);
  return now;
}

/** Two soft notes. Browsers block sound until the page has had a click, which starting
 *  the timer always is. */
export function chime() {
  try {
    const ctx = new AudioContext();
    [660, 880].forEach((hz, i) => {
      const at = ctx.currentTime + i * 0.22;
      const osc = ctx.createOscillator();
      const gain = ctx.createGain();
      osc.frequency.value = hz;
      gain.gain.setValueAtTime(0, at);
      gain.gain.linearRampToValueAtTime(0.18, at + 0.02);
      gain.gain.exponentialRampToValueAtTime(0.001, at + 0.6);
      osc.connect(gain).connect(ctx.destination);
      osc.start(at);
      osc.stop(at + 0.65);
    });
    setTimeout(() => void ctx.close(), 1500);
  } catch {}
}
