// Shared pieces: buttons, status lozenges, a chat input (enter sends, shift+enter
// breaks a line), markdown, and polling.
import { ArrowUp, Keyboard, Square } from "@phosphor-icons/react";
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ButtonHTMLAttributes, type HTMLAttributes, type ReactNode } from "react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { AuthError, type Status } from "./api.ts";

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

/** Linear-style status glyph: the shape says the state, colour only reinforces it.
 *  queued = dashed ring, working = half-filled, needs you = ring with "!",
 *  done = filled check, failed/stopped = ring with a cross. */
export function StatusIcon({ status, size = 14 }: { status: Status; size?: number }) {
  const c = {
    queued: "var(--grey)",
    running: "var(--blue)",
    blocked: "var(--yellow)",
    awaiting: "var(--purple)",
    done: "var(--green)",
    failed: "var(--red)",
    stopped: "var(--fg-3)",
  }[status];
  return (
    <svg
      className={`status-icon si-${status}`}
      width={size}
      height={size}
      viewBox="0 0 14 14"
      fill="none"
      aria-label={STATUS_WORD[status]}
      role="img"
    >
      {status === "queued" && <circle cx="7" cy="7" r="5.5" stroke={c} strokeWidth="1.5" strokeDasharray="2.2 1.85" />}
      {status === "running" && (
        <>
          <circle cx="7" cy="7" r="5.5" stroke={c} strokeWidth="1.5" />
          <path d="M7 3.5 A3.5 3.5 0 0 1 7 10.5 Z" fill={c} />
        </>
      )}
      {status === "blocked" && (
        <>
          <circle cx="7" cy="7" r="6.25" fill={c} />
          <path d="M7 3.6v4.1" stroke="var(--bg)" strokeWidth="1.6" strokeLinecap="round" />
          <circle cx="7" cy="10.1" r="0.95" fill="var(--bg)" />
        </>
      )}
      {status === "awaiting" && (
        <>
          <circle cx="7" cy="7" r="5.5" stroke={c} strokeWidth="1.5" />
          <circle cx="7" cy="7" r="2.6" fill={c} />
        </>
      )}
      {status === "done" && (
        <>
          <circle cx="7" cy="7" r="6.25" fill={c} />
          <path d="M4.4 7.2 6.2 9 9.7 5.3" stroke="var(--bg)" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
        </>
      )}
      {(status === "failed" || status === "stopped") && (
        <>
          <circle cx="7" cy="7" r="6.25" fill={c} />
          <path d="M4.9 4.9 9.1 9.1M9.1 4.9 4.9 9.1" stroke="var(--bg)" strokeWidth="1.6" strokeLinecap="round" />
        </>
      )}
    </svg>
  );
}

/** Kept for places that only want a hint of state (the "is working" line). */
export function Dot({ status }: { status: Status }) {
  return <StatusIcon status={status} size={12} />;
}

export const STATUS_WORD: Record<Status, string> = {
  queued: "Queued",
  running: "Working",
  blocked: "Needs you",
  awaiting: "Awaiting instructions",
  done: "Done",
  failed: "Failed",
  stopped: "Stopped",
};

/** Status lozenge, Atlassian-style: a small tinted pill with a dot. */
export function Lozenge({ status }: { status: Status }) {
  return (
    <span className={`lozenge lz-${status}`}>
      <StatusIcon status={status} size={12} />
      {STATUS_WORD[status]}
    </span>
  );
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
  /** before the text box, e.g. an attach button */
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
    } finally {
      setBusy(false);
      ref.current?.focus();
    }
  };
  return (
    <div className={`chat-input ${props.mono ? "mono" : ""}`}>
      {props.above && <div className="chat-input-above">{props.above}</div>}
      {props.leading}
      {/* The text box and send button share one pill, as in Messages. */}
      <div className="chat-field">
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
      {props.trailing}
      {props.onSendRaw && v && (
        <IconButton label="Type without Enter (Ctrl+Enter)" className="raw" disabled={busy} onClick={() => void send(true)}>
          <Keyboard size={18} />
        </IconButton>
      )}
      {props.onStop && !v.trim() && !props.ready ? (
        <IconButton label={props.stopLabel ?? "Stop (Esc)"} className="send stop" onClick={props.onStop}>
          <Square size={12} weight="fill" />
        </IconButton>
      ) : (
        <IconButton label="Send (Enter)" className="send" disabled={busy || (!v.trim() && !props.allowEmpty && !props.ready)} onClick={() => void send()}>
          <ArrowUp size={16} weight="bold" />
        </IconButton>
      )}
      </div>
    </div>
  );
}

/** Poll `fn` every `ms` while the page is visible. Keeps the last good data across
 *  refreshes, ignores responses that arrive out of order, and resets when `key` changes. */
export function usePoll<T>(fn: () => Promise<T>, ms: number, key: string): { data: T | null; error: string | null; refresh: () => void } {
  const [state, setState] = useState<{ key: string; data: T | null; error: string | null }>({ key, data: null, error: null });
  const fnRef = useRef(fn);
  fnRef.current = fn;
  const seq = useRef(0);
  const refresh = useCallback(() => {
    const mine = ++seq.current;
    fnRef.current().then(
      (data) => mine === seq.current && setState({ key, data, error: null }),
      (e: Error) => mine === seq.current && setState((s) => ({ ...s, key, error: e instanceof AuthError ? "auth" : e.message })),
    );
  }, [key]);
  useEffect(() => {
    refresh();
    const t = setInterval(() => !document.hidden && refresh(), ms);
    const vis = () => !document.hidden && refresh();
    document.addEventListener("visibilitychange", vis);
    return () => {
      clearInterval(t);
      document.removeEventListener("visibilitychange", vis);
      seq.current++;
    };
  }, [refresh, ms]);
  const fresh = state.key === key;
  return { data: fresh ? state.data : null, error: fresh ? state.error : null, refresh };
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

/** Keep the last value around for `ms` after it goes away, so a panel, modal or toast can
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

/** A sliding "you are here" indicator for a group of tabs or nav items: measures the
 *  active child (.on, aria-selected or aria-current) and hands its box to CSS as
 *  --ind-x/-y/-w/-h on the container, which draws it with ::before. Transitions only switch
 *  on after the first placement, so it doesn't sweep in from the corner on load. */
export function useIndicator<T extends HTMLElement>(active: unknown) {
  const ref = useRef<T>(null);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const place = () => {
      const on = el.querySelector<HTMLElement>(":scope > .on, :scope > [aria-selected='true'], :scope > [aria-current='page']");
      el.style.setProperty("--ind-o", on ? "1" : "0");
      if (!on) return;
      el.style.setProperty("--ind-x", `${on.offsetLeft}px`);
      el.style.setProperty("--ind-y", `${on.offsetTop}px`);
      el.style.setProperty("--ind-w", `${on.offsetWidth}px`);
      el.style.setProperty("--ind-h", `${on.offsetHeight}px`);
    };
    place();
    const ready = requestAnimationFrame(() => (el.dataset.ind = "ready"));
    const ro = new ResizeObserver(place);
    ro.observe(el);
    return () => {
      cancelAnimationFrame(ready);
      ro.disconnect();
    };
  }, [active]);
  return ref;
}
