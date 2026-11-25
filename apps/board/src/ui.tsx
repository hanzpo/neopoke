// Shared pieces: buttons, status glyphs, menus, toasts, a chat input (enter sends,
// shift+enter breaks a line) and markdown.
import { ArrowUp, Check, Keyboard, Square, X } from "@phosphor-icons/react";
import { useEffect, useLayoutEffect, useRef, useState, type ButtonHTMLAttributes, type HTMLAttributes, type InputHTMLAttributes, type ReactNode } from "react";
import Markdown from "react-markdown";
import { setPrefs } from "./prefs.ts";
import remarkGfm from "remark-gfm";
import type { Status, Task } from "./api.ts";
import { useEscape, type LoadError } from "./hooks.ts";

export function Button({
  variant = "secondary",
  className = "",
  ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: "primary" | "secondary" | "subtle" }) {
  return <button type="button" className={`btn btn-${variant} ${className}`} {...rest} />;
}

export function IconButton({ label, children, className = "", ...rest }: ButtonHTMLAttributes<HTMLButtonElement> & { label: string }) {
  return (
    <button type="button" className={`icon-btn ${className}`} aria-label={label} title={label} {...rest}>
      {children}
    </button>
  );
}

const GLYPH = "var(--glyph)";

/** Linear's workflow glyphs: backlog = dotted ring, queued = dashed ring, working = half pie,
 *  awaiting = three-quarter pie, needs you = filled "!", done = filled check, failed/stopped = filled cross. */
export function StatusIcon({ status, size = 14 }: { status: Status; size?: number }) {
  const c = {
    backlog: "var(--text-4)",
    queued: "var(--text-3)",
    running: "var(--yellow)",
    blocked: "var(--orange)",
    awaiting: "var(--green)",
    done: "var(--indigo)",
    failed: "var(--red)",
    stopped: "var(--text-3)",
  }[status];
  return (
    <svg className={`status-icon si-${status}`} width={size} height={size} viewBox="0 0 14 14" fill="none" aria-label={STATUS_WORD[status]} role="img">
      {status === "backlog" && <circle cx="7" cy="7" r="5.5" stroke={c} strokeWidth="1.4" strokeDasharray="0.8 2.4" strokeLinecap="round" />}
      {status === "queued" && <circle cx="7" cy="7" r="6" stroke={c} strokeWidth="1.5" strokeDasharray="1.4 1.74" strokeDashoffset="0.65" />}
      {status === "running" && (
        <>
          <rect x="1" y="1" width="12" height="12" rx="6" stroke={c} strokeWidth="1.5" />
          <path fill={c} d="M7 3.5a3.5 3.5 0 0 1 0 7z" />
        </>
      )}
      {status === "awaiting" && (
        <>
          <rect x="1" y="1" width="12" height="12" rx="6" stroke={c} strokeWidth="1.5" />
          <path fill={c} d="M7 7V3.5A3.5 3.5 0 1 1 3.5 7z" />
        </>
      )}
      {status === "blocked" && (
        <>
          <circle cx="7" cy="7" r="7" fill={c} />
          <path d="M7 3.6v3.9" stroke={GLYPH} strokeWidth="1.6" strokeLinecap="round" />
          <circle cx="7" cy="10.1" r="0.95" fill={GLYPH} />
        </>
      )}
      {status === "done" && (
        <path
          fill={c}
          fillRule="evenodd"
          clipRule="evenodd"
          d="M7 0C3.13401 0 0 3.13401 0 7C0 10.866 3.13401 14 7 14C10.866 14 14 10.866 14 7C14 3.13401 10.866 0 7 0ZM11.101 5.10104C11.433 4.76909 11.433 4.23091 11.101 3.89896C10.7691 3.56701 10.2309 3.56701 9.89896 3.89896L5.5 8.29792L4.10104 6.89896C3.7691 6.56701 3.2309 6.56701 2.89896 6.89896C2.56701 7.2309 2.56701 7.7691 2.89896 8.10104L4.89896 10.101C5.2309 10.433 5.7691 10.433 6.10104 10.101L11.101 5.10104Z"
        />
      )}
      {(status === "failed" || status === "stopped") && (
        <>
          <circle cx="7" cy="7" r="7" fill={c} />
          <path d="M4.7 4.7 9.3 9.3M9.3 4.7 4.7 9.3" stroke={GLYPH} strokeWidth="1.5" strokeLinecap="round" />
        </>
      )}
    </svg>
  );
}

export const STATUS_WORD: Record<Status, string> = {
  backlog: "Backlog",
  queued: "Queued",
  running: "Working",
  blocked: "Needs you",
  awaiting: "Awaiting instructions",
  done: "Done",
  failed: "Failed",
  stopped: "Stopped",
};

export const repoShort = (repo: string | null | undefined) => (repo ? repo.replace(/^[^/]+\//, "") : null);

/** The agent a task runs, by name. */
export const agentName = (t: Task) => t.agent_name ?? "Claude";

/** A blocked task's question without the "waiting on Hanz:" the daemon puts before it. */
export const askOf = (t: Task) => (t.status === "blocked" && t.progress ? t.progress.replace(/^waiting on Hanz: /, "") : null);

export function Lozenge({ status }: { status: Status }) {
  return (
    <span className="status-label">
      <StatusIcon status={status} />
      {STATUS_WORD[status]}
    </span>
  );
}

/** Who wrote the messages below: an avatar, a name and the time, as on a Linear comment. */
export function Who({ avatar, name, time }: { avatar: ReactNode; name: string; time?: string | null }) {
  return (
    <div className="msg-who">
      <span className="who-avatar">{avatar}</span>
      <span className="who-name">{name}</span>
      {time && <span className="who-time">{time}</span>}
    </div>
  );
}

/** A round letter avatar for an agent. */
export function Initial({ name }: { name: string }) {
  return <span className="initial">{name.charAt(0).toUpperCase()}</span>;
}

export const isFinished = (s: Status) => s === "done" || s === "failed" || s === "stopped";

/** Show/hide state for finished tasks, shared by the board and quick jobs. */
export interface HiddenControls {
  showHidden: boolean;
  toggle: () => void;
  count: number;
  hideAll: () => void;
}

/** Wall-clock duration between two timestamps (or until now). */
export function duration(from: string | null | undefined, to?: string | null): string {
  if (!from) return "";
  const s = Math.max(0, ((to ? Date.parse(to) : Date.now()) - Date.parse(from)) / 1000);
  if (s < 60) return `${Math.round(s)}s`;
  if (s < 3600) return `${Math.round(s / 60)}m`;
  return `${Math.floor(s / 3600)}h ${Math.round((s % 3600) / 60)}m`;
}

export function ago(iso: string | null | undefined): string {
  if (!iso) return "";
  const s = Math.max(0, (Date.now() - Date.parse(iso)) / 1000);
  if (s < 45) return "Just now";
  if (s < 3600) return `${Math.round(s / 60)}m ago`;
  if (s < 86400) return `${Math.round(s / 3600)}h ago`;
  return `${Math.round(s / 86400)}d ago`;
}

export function Md({ children }: { children: string }) {
  return (
    <div className="md">
      <Markdown remarkPlugins={[remarkGfm]} components={{ a: ({ node: _n, ...p }) => <a {...p} target="_blank" rel="noreferrer" /> }}>
        {children}
      </Markdown>
    </div>
  );
}

/** Text box that grows with its content. Enter sends; shift+enter adds a line. */
export function ChatInput(props: {
  placeholder: string;
  onSend: (text: string) => Promise<unknown> | void;
  mono?: boolean;
  allowEmpty?: boolean;
  autoFocus?: boolean;
  trailing?: ReactNode;
  /** in the bar under the text box, e.g. an attach button */
  leading?: ReactNode;
  /** a full-width row above the text box, e.g. attached pictures */
  above?: ReactNode;
  /** something besides text is ready to send */
  ready?: boolean;
  /** files pasted into the text box */
  onPasteFiles?: (files: File[]) => void;
  /** something is working: an empty box shows a stop button instead of send, and Esc stops */
  onStop?: () => void;
  stopLabel?: string;
  /** send the text as it is, with no Enter after it (Ctrl+Enter, or the keyboard button) */
  onSendRaw?: (text: string) => Promise<unknown> | void;
}) {
  const [v, setV] = useState("");
  const [busy, setBusy] = useState(false);
  const ref = useRef<HTMLTextAreaElement>(null);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    // Empty, it keeps its one-row height: measured while hidden (the phone's chat list), it would collapse.
    if (!v) {
      el.style.height = "";
      return;
    }
    el.style.height = "0px";
    el.style.height = `${Math.min(el.scrollHeight, 220)}px`;
  }, [v]);
  const send = async (raw = false) => {
    const text = raw ? v : v.trim();
    if ((!text && !props.allowEmpty && !props.ready) || busy) return;
    setBusy(true);
    setV("");
    try {
      await (raw && props.onSendRaw ? props.onSendRaw(text) : props.onSend(text));
    } catch {
      // Not sent: put the words back unless something new was typed meanwhile.
      setV((now) => now || text);
    } finally {
      setBusy(false);
      ref.current?.focus();
    }
  };
  const idle = busy || (!v.trim() && !props.allowEmpty && !props.ready);
  return (
    <div className={`composer ${props.mono ? "mono" : ""}`} onClick={(e) => e.target === e.currentTarget && ref.current?.focus()}>
      {props.above}
      <textarea
        ref={ref}
        rows={1}
        value={v}
        autoFocus={props.autoFocus}
        placeholder={props.placeholder}
        onChange={(e) => setV(e.target.value)}
        onPaste={(e) => {
          const files = [...e.clipboardData.files].filter((f) => f.type.startsWith("image/"));
          if (!files.length || !props.onPasteFiles) return;
          e.preventDefault();
          props.onPasteFiles(files);
        }}
        onKeyDown={(e) => {
          if (e.key === "Escape" && props.onStop && !v.trim()) {
            e.preventDefault();
            e.stopPropagation();
            props.onStop();
            return;
          }
          if (e.key === "Enter" && (e.ctrlKey || e.metaKey) && props.onSendRaw && v) {
            e.preventDefault();
            void send(true);
            return;
          }
          if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
            e.preventDefault();
            void send();
          }
        }}
      />
      <div className="composer-bar">
        {props.leading}
        <span className="grow" />
        {props.trailing}
        {props.onSendRaw && v && (
          <IconButton label="Type without Enter (Ctrl+Enter)" disabled={busy} onClick={() => void send(true)}>
            <Keyboard size={15} />
          </IconButton>
        )}
        {props.onStop && !v.trim() && !props.ready ? (
          <IconButton label={props.stopLabel ?? "Stop (Esc)"} className="send stop" onClick={props.onStop}>
            <Square size={10} weight="fill" />
          </IconButton>
        ) : (
          <IconButton label="Send (Enter)" className="send" disabled={idle} onClick={() => void send()}>
            <ArrowUp size={14} weight="bold" />
          </IconButton>
        )}
      </div>
    </div>
  );
}

/** Scroll container that sticks to the bottom unless the reader has scrolled up. `onTop`
 *  fires as the reader nears the top; when `head` (the first item) changes, older items
 *  went in above and the view stays on what the reader was looking at. */
export function StickyScroll({
  children,
  watch,
  head,
  onTop,
  className = "",
  ...rest
}: {
  children: ReactNode;
  watch: unknown;
  head?: unknown;
  onTop?: () => void;
  className?: string;
} & Omit<HTMLAttributes<HTMLDivElement>, "children" | "className">) {
  const el = useRef<HTMLDivElement>(null);
  const stuck = useRef(true);
  const last = useRef({ head, height: 0, top: 0 });
  useLayoutEffect(() => {
    const t = el.current;
    if (!t) return;
    if (head !== last.current.head && !stuck.current) {
      // Browsers with scroll anchoring may have moved it already; Safari has not.
      const want = last.current.top + t.scrollHeight - last.current.height;
      if (Math.abs(t.scrollTop - want) > 1) t.scrollTop = want;
    }
    last.current = { head, height: t.scrollHeight, top: t.scrollTop };
  });
  useLayoutEffect(() => {
    if (stuck.current && el.current) el.current.scrollTop = el.current.scrollHeight;
  }, [watch]);
  return (
    <div
      {...rest}
      ref={el}
      className={`sticky-scroll ${className}`}
      onScroll={(e) => {
        const t = e.currentTarget;
        stuck.current = t.scrollHeight - t.scrollTop - t.clientHeight < 48;
        last.current = { ...last.current, height: t.scrollHeight, top: t.scrollTop };
        if (t.scrollTop < 400) onTop?.();
      }}
    >
      {children}
    </div>
  );
}

const reducedMotion = () => typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;

/** Keep the last value around for `ms` after it goes away, so a modal or toast can
 *  animate out before it unmounts. `leaving` is true during that exit. */
export function usePresence<T>(value: T | null | undefined | false, ms = 180): { value: T | null; leaving: boolean } {
  const [kept, setKept] = useState<T | null>(value || null);
  useEffect(() => {
    if (value) return setKept(value);
    if (reducedMotion()) return setKept(null);
    const t = setTimeout(() => setKept(null), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return { value: value || kept, leaving: !value && !!kept };
}

/** Close a popover on a click outside `ref` or on Escape. */
export function useDismiss(ref: React.RefObject<HTMLElement | null>, close: () => void, open: boolean) {
  const fn = useRef(close);
  fn.current = close;
  useEscape(close, open);
  useEffect(() => {
    if (!open) return;
    const down = (e: PointerEvent) => !ref.current?.contains(e.target as Node) && fn.current();
    addEventListener("pointerdown", down);
    return () => removeEventListener("pointerdown", down);
  }, [open, ref]);
}

/** A text field that ends once: Enter or leaving the field commits the trimmed text,
 *  Escape cancels. Keys typed in it stay in it. */
export function InlineEdit({
  value = "",
  onCommit,
  onCancel,
  ...rest
}: { value?: string; onCommit: (v: string) => void; onCancel: () => void } & Omit<InputHTMLAttributes<HTMLInputElement>, "value" | "defaultValue" | "onBlur" | "onKeyDown">) {
  const ended = useRef(false);
  const end = (commit: boolean, v: string) => {
    if (ended.current) return;
    ended.current = true;
    if (commit) onCommit(v.trim());
    else onCancel();
  };
  return (
    <input
      autoFocus
      {...rest}
      defaultValue={value}
      onBlur={(e) => end(true, e.currentTarget.value)}
      onKeyDown={(e) => {
        e.stopPropagation();
        if (e.nativeEvent.isComposing) return;
        if (e.key === "Enter") (e.preventDefault(), end(true, e.currentTarget.value));
        if (e.key === "Escape") (e.preventDefault(), end(false, value));
      }}
    />
  );
}

/** A failed load, as a banner. Signing out and "can't reach neo" are the shell's to show. */
export function ErrorBanner({ error }: { error: LoadError | string | null | undefined }) {
  if (!error) return null;
  if (typeof error !== "string" && error.kind !== "failed") return null;
  return (
    <div className="banner" role="alert">
      {typeof error === "string" ? error : error.message}
    </div>
  );
}

/** A button that opens a popover list. Closes on a pick, a click outside, or Escape. */
export function Menu(p: {
  button: (open: boolean, toggle: () => void) => ReactNode;
  children: (close: () => void) => ReactNode;
  align?: "start" | "end";
  up?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLSpanElement>(null);
  useDismiss(ref, () => setOpen(false), open);
  return (
    <span className="menu-wrap" ref={ref}>
      {p.button(open, () => setOpen(!open))}
      {open && (
        <div className={`menu ${p.align === "end" ? "end" : ""} ${p.up ? "up" : ""}`} role="menu">
          {p.children(() => setOpen(false))}
        </div>
      )}
    </span>
  );
}

export function MenuItem(p: { icon?: ReactNode; label: string; hint?: string; checked?: boolean; active?: boolean; onClick: () => void; onMouseMove?: () => void }) {
  return (
    <button type="button" role="menuitem" className={`menu-item ${p.active ? "on" : ""}`} onClick={p.onClick} onMouseMove={p.onMouseMove}>
      {p.icon}
      <span className="menu-label">{p.label}</span>
      {p.hint && <span className="menu-hint">{p.hint}</span>}
      {p.checked && <Check size={14} weight="bold" className="menu-check" />}
    </button>
  );
}

/** A drag handle on the edge of a pane that sets its width, kept per device. `edge` is
 *  the side of the pane the handle sits on; double-click puts the default back. */
export function Resizer({ name, edge, min, max }: { name: string; edge: "left" | "right"; min: number; max: number }) {
  const start = (e: React.PointerEvent<HTMLDivElement>) => {
    const pane = e.currentTarget.parentElement!;
    const from = e.clientX;
    const width = pane.getBoundingClientRect().width;
    e.currentTarget.setPointerCapture(e.pointerId);
    document.documentElement.classList.add("resizing");
    const move = (m: PointerEvent) => {
      const d = edge === "right" ? m.clientX - from : from - m.clientX;
      setPrefs((p) => ({ widths: { ...p.widths, [name]: Math.round(Math.min(max, Math.max(min, width + d))) } }));
    };
    const up = () => {
      document.documentElement.classList.remove("resizing");
      removeEventListener("pointermove", move);
      removeEventListener("pointerup", up);
    };
    addEventListener("pointermove", move);
    addEventListener("pointerup", up);
  };
  return (
    <div
      className={`resizer resizer-${edge}`}
      role="separator"
      aria-orientation="vertical"
      onPointerDown={start}
      onDoubleClick={() => setPrefs((p) => ({ widths: Object.fromEntries(Object.entries(p.widths).filter(([k]) => k !== name)) }))}
    />
  );
}

/** The panes' widths as CSS variables, e.g. --w-notes. */
export const widthVars = (widths: Record<string, number>) =>
  Object.fromEntries(Object.entries(widths).map(([k, v]) => [`--w-${k}`, `${v}px`])) as React.CSSProperties;

export type Toast = { text: string; undo?: () => void };

export function ToastBar({ toast, onClose }: { toast: Toast | null; onClose: () => void }) {
  if (!toast) return null;
  if (!toastIds.has(toast)) toastIds.set(toast, ++toastSeq);
  return <ToastItem key={toastIds.get(toast)} toast={toast} onClose={onClose} />;
}
const toastIds = new WeakMap<Toast, number>();
let toastSeq = 0;

/** Sonner's rules: 4s on screen, the clock stops while hovered or while the tab is
 *  hidden, a close button, and a flick down dismisses it. */
function ToastItem({ toast, onClose }: { toast: Toast; onClose: () => void }) {
  const [paused, setPaused] = useState(false);
  const [hidden, setHidden] = useState(document.hidden);
  const [dy, setDy] = useState(0);
  const left = useRef(4000);
  useEffect(() => {
    const v = () => setHidden(document.hidden);
    document.addEventListener("visibilitychange", v);
    return () => document.removeEventListener("visibilitychange", v);
  }, []);
  useEffect(() => {
    if (paused || hidden) return;
    const start = Date.now();
    const t = setTimeout(onClose, left.current);
    return () => {
      clearTimeout(t);
      left.current -= Date.now() - start;
    };
  }, [paused, hidden, onClose]);
  const drag = (e: React.PointerEvent<HTMLDivElement>) => {
    if ((e.target as HTMLElement).closest("button")) return;
    const y0 = e.clientY;
    const t0 = Date.now();
    e.currentTarget.setPointerCapture(e.pointerId);
    const move = (m: PointerEvent) => setDy(Math.max(0, m.clientY - y0));
    const up = (u: PointerEvent) => {
      removeEventListener("pointermove", move);
      removeEventListener("pointerup", up);
      const d = u.clientY - y0;
      if (d > 40 || d / Math.max(1, Date.now() - t0) > 0.11) onClose();
      else setDy(0);
    };
    addEventListener("pointermove", move);
    addEventListener("pointerup", up);
  };
  return (
    <div
      className="toast"
      role="status"
      style={dy ? { transform: `translateY(${dy}px)`, transition: "none" } : undefined}
      onPointerEnter={() => setPaused(true)}
      onPointerLeave={() => setPaused(false)}
      onPointerDown={drag}
    >
      <span>{toast.text}</span>
      {toast.undo && (
        <button
          className="toast-undo"
          onClick={() => {
            toast.undo?.();
            onClose();
          }}
        >
          Undo
        </button>
      )}
      <IconButton label="Dismiss" className="small toast-close" onClick={onClose}>
        <X size={12} />
      </IconButton>
    </div>
  );
}

let show: ((t: Toast | null) => void) | null = null;

/** Show a toast from anywhere; the shell's Toaster draws it. A new one replaces the last. */
export const toast = (t: Toast | string) => show?.(typeof t === "string" ? { text: t } : t);

/** Where toasts appear. Mounted once, by the shell. */
export function Toaster() {
  const [t, setT] = useState<Toast | null>(null);
  useEffect(() => {
    show = setT;
    return () => void (show = null);
  }, []);
  return <ToastBar toast={t} onClose={() => setT(null)} />;
}
