import { ArrowCounterClockwise, Pause, Play } from "@phosphor-icons/react";
import { useEffect, type ReactNode } from "react";
import { useHotkey } from "./hooks.ts";
import {
  chime,
  clock,
  LENGTHS,
  pause,
  remaining,
  reset,
  setFocus,
  setLength,
  setMode,
  settle,
  start,
  total,
  useFocus,
  useNow,
  type Mode,
} from "./focus.ts";
import { IconButton, toast } from "./ui.tsx";

const R = 140;
const LOOP = 2 * Math.PI * R;

/** One goal and a countdown, with a break between sessions. */
export function FocusView({ extra }: { extra: ReactNode }) {
  const f = useFocus();
  const now = useNow(f.run.kind === "running");
  const left = remaining(f, now);
  const running = f.run.kind === "running";
  const toggle = () => setFocus((x) => (x.run.kind === "running" ? pause(x, Date.now()) : start(x, Date.now())));
  useHotkey(" ", toggle);

  return (
    <>
      <header className="view-head">
        <h1 className="view-title">Focus</h1>
        <span className="grow" />
        <div className="tabs" role="radiogroup" aria-label="Timer">
          {(["focus", "break"] as Mode[]).map((m) => (
            <button
              key={m}
              role="radio"
              aria-checked={f.mode === m}
              className={f.mode === m ? "on" : ""}
              onClick={() => setFocus((x) => setMode(x, m))}
            >
              {m === "focus" ? "Focus" : "Break"}
            </button>
          ))}
        </div>
        {extra}
      </header>
      <div className="view-body view-focus">
        <input
          className="focus-goal"
          value={f.goal}
          onChange={(e) => {
            const goal = e.target.value;
            setFocus((x) => ({ ...x, goal }));
          }}
          onKeyDown={(e) => (e.key === "Enter" || e.key === "Escape") && e.currentTarget.blur()}
          placeholder="What are you working on?"
          aria-label="Goal"
          spellCheck={false}
        />
        <div className={`focus-dial ${f.run.kind} ${f.mode}`}>
          <svg viewBox="0 0 300 300" aria-hidden>
            <circle className="focus-track" cx="150" cy="150" r={R} />
            <circle
              className="focus-arc"
              cx="150"
              cy="150"
              r={R}
              strokeDasharray={LOOP}
              strokeDashoffset={LOOP * (1 - left / total(f))}
              transform="rotate(-90 150 150)"
            />
          </svg>
          <time className="focus-time" role="timer">
            {clock(left)}
          </time>
        </div>
        <div className="focus-controls">
          {f.run.kind === "idle" && (
            <div className="tabs" role="radiogroup" aria-label="Length">
              {LENGTHS[f.mode].map((m) => (
                <button
                  key={m}
                  role="radio"
                  aria-checked={f.minutes[f.mode] === m}
                  className={f.minutes[f.mode] === m ? "on" : ""}
                  onClick={() => setFocus((x) => setLength(x, m))}
                >
                  {m}m
                </button>
              ))}
            </div>
          )}
          <button className="btn btn-primary focus-go" onClick={toggle} title="Space">
            {running ? <Pause size={14} weight="fill" /> : <Play size={14} weight="fill" />}
            {running ? "Pause" : f.run.kind === "paused" ? "Resume" : "Start"}
          </button>
          {f.run.kind !== "idle" && (
            <IconButton label="Reset" onClick={() => setFocus(reset)}>
              <ArrowCounterClockwise size={15} />
            </IconButton>
          )}
        </div>
      </div>
    </>
  );
}

/** Keeps the session's time on every view: puts the time left in the tab title, ends a
 *  session whose time is up, and chimes if it ended while the page was open. Its own
 *  component so the tick re-renders only this. */
export function FocusClock({ title }: { title: string }) {
  const f = useFocus();
  const running = f.run.kind === "running";
  const now = useNow(running, 1000);
  const endsAt = f.run.kind === "running" ? f.run.endsAt : 0;
  const mode = f.mode;
  useEffect(() => {
    if (!endsAt) return;
    // Time ran out while the page was closed: end it quietly.
    if (endsAt <= Date.now()) return setFocus((x) => settle(x, Date.now()));
    // A hidden tab may run this late, which is fine: it still chimes.
    const t = setTimeout(() => {
      setFocus((x) => settle(x, Infinity));
      chime();
      toast(mode === "focus" ? "Time for a break" : "Break's over");
    }, endsAt - Date.now());
    return () => clearTimeout(t);
  }, [endsAt, mode]);
  const left = running || f.run.kind === "paused" ? clock(remaining(f, now)) : null;
  useEffect(() => {
    document.title = left ? `${mode === "break" ? "Break " : ""}${left} · ${title}` : title;
  }, [left, title, mode]);
  return null;
}

/** The time left, beside Focus in the sidebar, while a session runs or is paused. */
export function FocusBadge() {
  const f = useFocus();
  const now = useNow(f.run.kind === "running", 1000);
  if (f.run.kind !== "running" && f.run.kind !== "paused") return null;
  return <span className="nav-badge">{clock(remaining(f, now))}</span>;
}
