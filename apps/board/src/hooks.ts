// The board's building blocks for talking to neo and for the keyboard. Every page loads,
// edits, saves and listens for keys through these, so a fix here fixes every page.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AuthError, UnreachableError } from "./api.ts";

/** Why a load failed. `offline` is shown once, by the shell; `auth` signs out. */
export type LoadError = { kind: "auth" | "offline" | "failed"; message: string };

export function toLoadError(e: unknown): LoadError {
  if (e instanceof AuthError) return { kind: "auth", message: "Signed out" };
  if (e instanceof UnreachableError) return { kind: "offline", message: e.message };
  return { kind: "failed", message: e instanceof Error ? e.message : String(e) };
}

function isAbortError(e: unknown): boolean {
  return e instanceof DOMException && e.name === "AbortError";
}

export type ResourceState<T> =
  | { key: string; status: "loading"; data: null; error: null }
  | { key: string; status: "ready"; data: T; error: LoadError | null }
  | { key: string; status: "error"; data: null; error: LoadError };

export interface Resource<T> {
  status: "loading" | "ready" | "error";
  /** the last good data for this key, kept while a reload fails */
  data: T | null;
  error: LoadError | null;
  refresh: () => void;
  /** Change the data here as a reply would. Replies to loads already in flight are dropped. */
  mutate: (change: (d: T) => T) => void;
  /** Show `change` now and run `call`. Loads that land while it runs are dropped, and it
   *  reloads once the last call settles, which also undoes the change if the call failed. */
  act: <R>(call: () => Promise<R>, change?: (d: T) => T) => Promise<R>;
}

/** Data from neo for `key`: loaded once, again when `on` changes, and every `every` ms
 *  while the page is visible. Out-of-order replies are aborted/dropped. While stale-while-revalidate
 *  (`status === "ready"`), "can't reach neo" waits for three misses in a row; initial loads
 *  surface offline errors promptly so non-polling views never hang forever on a skeleton. */
export function useResource<T>(fn: (signal: AbortSignal) => Promise<T>, { key, every = 0, on }: { key: string; every?: number; on?: unknown }): Resource<T> {
  const [slot, setSlot] = useState<ResourceState<T>>({ key, status: "loading", data: null, error: null });
  const fnRef = useRef(fn);
  fnRef.current = fn;
  const seq = useRef(0);
  const misses = useRef(0);
  const acting = useRef(0);
  const ctlRef = useRef<AbortController | null>(null);

  const refresh = useCallback(() => {
    if (acting.current) return;
    ctlRef.current?.abort();
    const ctl = new AbortController();
    ctlRef.current = ctl;
    const mine = ++seq.current;
    fnRef.current(ctl.signal).then(
      (data) => {
        if (ctl.signal.aborted || mine !== seq.current || acting.current) return;
        misses.current = 0;
        setSlot({ key, status: "ready", data, error: null });
      },
      (e: unknown) => {
        if (ctl.signal.aborted || isAbortError(e) || mine !== seq.current || acting.current) return;
        const error = toLoadError(e);
        setSlot((s) => {
          if (s.key === key && s.status === "ready") {
            if (error.kind === "offline" && ++misses.current < 3) return s;
            return { key, status: "ready", data: s.data, error };
          }
          return { key, status: "error", data: null, error };
        });
      },
    );
  }, [key]);

  const mutate = useCallback(
    (change: (d: T) => T) => {
      ctlRef.current?.abort();
      seq.current++;
      setSlot((s) => (s.key === key && s.status === "ready" ? { ...s, data: change(s.data) } : s));
    },
    [key],
  );

  const act = useCallback(
    async <R>(call: () => Promise<R>, change?: (d: T) => T): Promise<R> => {
      acting.current++;
      if (change) mutate(change);
      else {
        ctlRef.current?.abort();
        seq.current++;
      }
      try {
        return await call();
      } finally {
        if (--acting.current === 0) refresh();
      }
    },
    [mutate, refresh],
  );

  // Initial load + refetch on key/trigger (`on`) change only; changing `every` won't force an extra immediate fetch.
  useEffect(() => {
    refresh();
    return () => {
      ctlRef.current?.abort();
      ctlRef.current = null;
      seq.current++;
      misses.current = 0;
    };
  }, [refresh, on]);

  // Separate polling interval effect so flipping `every` (e.g. SSE reconnect) doesn't double-fetch.
  useEffect(() => {
    if (!every) return;
    const vis = () => !document.hidden && refresh();
    const t = setInterval(vis, every);
    document.addEventListener("visibilitychange", vis);
    return () => {
      clearInterval(t);
      document.removeEventListener("visibilitychange", vis);
    };
  }, [refresh, every]);

  const fresh = slot.key === key;
  return {
    status: fresh ? slot.status : "loading",
    data: fresh ? slot.data : null,
    error: fresh ? slot.error : null,
    refresh,
    mutate,
    act,
  };
}

/** A one-off action (a button, a form): one run at a time, the error cleared on retry,
 *  and nothing set after the component is gone. */
export function useAction<A extends unknown[]>(fn: (...a: A) => Promise<unknown>) {
  const [state, setState] = useState<{ busy: boolean; error: string | null }>({ busy: false, error: null });
  const fnRef = useRef(fn);
  fnRef.current = fn;
  const running = useRef(false);
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => void (alive.current = false);
  }, []);
  const run = useCallback(async (...a: A) => {
    if (running.current) return;
    running.current = true;
    setState({ busy: true, error: null });
    try {
      await fnRef.current(...a);
      if (alive.current) setState({ busy: false, error: null });
    } catch (e) {
      if (alive.current) setState({ busy: false, error: toLoadError(e).message });
    } finally {
      running.current = false;
    }
  }, []);
  const reset = useCallback(() => setState((s) => ({ ...s, error: null })), []);
  return { run, busy: state.busy, error: state.error, reset };
}

/** Saves a value one request at a time. While one is in flight, only the newest value
 *  waits; replies are applied only when nothing newer is waiting, so a slow reply can't
 *  put back what was just typed. */
export function useSaver<T>(save: (v: T) => Promise<T>, onSaved: (v: T) => void, onError: (e: string) => void) {
  const fns = useRef({ save, onSaved, onError });
  fns.current = { save, onSaved, onError };
  const inFlight = useRef(false);
  const next = useRef<{ v: T } | null>(null);
  const pump = useCallback(async () => {
    if (inFlight.current || !next.current) return;
    const { v } = next.current;
    next.current = null;
    inFlight.current = true;
    try {
      const saved = await fns.current.save(v);
      if (!next.current) fns.current.onSaved(saved);
    } catch (e) {
      fns.current.onError(toLoadError(e).message);
    } finally {
      inFlight.current = false;
      void pump();
    }
  }, []);
  return useCallback(
    (v: T) => {
      next.current = { v };
      void pump();
    },
    [pump],
  );
}

/** Results of `fn(q, signal)` after `q` has been still for `ms`; null for an empty query.
 *  Superseded or unmounted requests are aborted so a slow reply never replaces a newer one. */
export function useSearch<T>(fn: (q: string, signal: AbortSignal) => Promise<T>, q: string, fallback: T, ms = 150): T | null {
  const [hits, setHits] = useState<T | null>(null);
  const fnRef = useRef({ fn, fallback });
  fnRef.current = { fn, fallback };
  useEffect(() => {
    if (!q.trim()) return setHits(null);
    let live = true;
    const ctl = new AbortController();
    const t = setTimeout(
      () =>
        void fnRef.current.fn(q, ctl.signal).then(
          (h) => live && !ctl.signal.aborted && setHits(h),
          (e) => {
            if (!live || ctl.signal.aborted || isAbortError(e)) return;
            setHits(fnRef.current.fallback);
          },
        ),
      ms,
    );
    return () => {
      live = false;
      clearTimeout(t);
      ctl.abort();
    };
  }, [q, ms]);
  return hits;
}

/** State kept in localStorage under `name`. A stored value that fails `valid` reads as `fallback`. */
export function useStored<T>(name: string, fallback: T, valid: (v: unknown) => boolean = (v) => typeof v === typeof fallback) {
  const [v, setV] = useState<T>(() => {
    try {
      const raw = localStorage.getItem(name);
      if (raw === null) return fallback;
      const parsed: unknown = JSON.parse(raw);
      return valid(parsed) ? (parsed as T) : fallback;
    } catch {
      return fallback;
    }
  });
  useEffect(() => {
    try {
      localStorage.setItem(name, JSON.stringify(v));
    } catch {}
  }, [name, v]);
  return [v, setV] as const;
}

/** Whether keys typed into this element are text, not shortcuts. */
export const typing = (t: EventTarget | null) =>
  t instanceof HTMLElement &&
  (/^(TEXTAREA|INPUT|SELECT)$/.test(t.tagName) || t.isContentEditable || !!t.closest(".cm-editor, .term-host"));

// Escape closes the top layer only: a menu over a dialog over a task page. Layers stack
// in the order they open.
type Layer = { close: () => void; page: boolean };
const layers: Layer[] = [];
let listening = false;
function onEscape(e: KeyboardEvent) {
  if (e.key !== "Escape" || e.defaultPrevented || e.isComposing) return;
  const top = layers.at(-1);
  if (!top || (top.page && typing(e.target))) return;
  e.preventDefault();
  top.close();
}

/** Make this a layer Escape closes while `open`. A `page` (an open task, a selected row)
 *  ignores Escape typed in a text box and doesn't block shortcuts; a menu or dialog does both. */
export function useEscape(close: () => void, open = true, { page = false } = {}) {
  const ref = useRef(close);
  ref.current = close;
  useEffect(() => {
    if (!open) return;
    if (!listening) {
      addEventListener("keydown", onEscape);
      listening = true;
    }
    const layer: Layer = { close: () => ref.current(), page };
    layers.push(layer);
    return () => void layers.splice(layers.indexOf(layer), 1);
  }, [open, page]);
}

const covered = () => layers.some((l) => !l.page);

/** A shortcut. `mod+k` is ⌘K or Ctrl+K and works while typing; a bare key ("n", "/",
 *  "ArrowDown") doesn't fire while typing, with a modifier held, or under a menu or dialog. */
export function useHotkey(keys: string | string[], handler: (e: KeyboardEvent) => void, when = true) {
  const ref = useRef(handler);
  ref.current = handler;
  const list = (Array.isArray(keys) ? keys : [keys]).join("|");
  useEffect(() => {
    if (!when) return;
    const want = list.split("|");
    const k = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.isComposing) return;
      const mod = e.metaKey || e.ctrlKey;
      const hit = want.some((w) =>
        w.startsWith("mod+")
          ? mod && !e.altKey && e.key.toLowerCase() === w.slice(4)
          : !mod && !e.altKey && e.key === w && !typing(e.target) && !covered(),
      );
      if (!hit) return;
      e.preventDefault();
      ref.current(e);
    };
    addEventListener("keydown", k);
    return () => removeEventListener("keydown", k);
  }, [list, when]);
}

type PendingSlot<P> = {
  id: number;
  item: P;
  status: "sending" | "sent";
  revoked?: boolean;
};

function revokeItemBlobs(item: unknown) {
  if (!item || typeof item !== "object" || !("pictures" in item)) return;
  const pics = (item as { pictures?: unknown }).pictures;
  if (!Array.isArray(pics)) return;
  for (const pic of pics) {
    if (pic && typeof pic === "object" && "preview" in pic) {
      const url = (pic as { preview?: unknown }).preview;
      if (typeof url === "string" && url.startsWith("blob:") && typeof URL.revokeObjectURL === "function") URL.revokeObjectURL(url);
    }
  }
}

/** Messages sent but not yet in the thread, shown at once. Each pending message tracks
 *  explicit lifecycle (`sending` -> `sent` -> evicted once matched in `entries`), revoking
 *  object blob URLs on eviction/unmount so old messages never leak memory or resurrect. */
export function usePending<P, E>(
  key: string,
  entries: readonly E[] | null | undefined,
  matches: (e: E, p: P) => boolean,
  onEvict?: (p: P) => void,
) {
  const [state, setState] = useState<{ key: string; list: PendingSlot<P>[] }>({ key, list: [] });
  const seq = useRef(0);
  const matchesRef = useRef(matches);
  matchesRef.current = matches;
  const onEvictRef = useRef(onEvict);
  onEvictRef.current = onEvict;
  const listRef = useRef<PendingSlot<P>[]>([]);

  const list = state.key === key ? state.list : [];
  listRef.current = list;

  const evictItem = useCallback((item: P) => {
    revokeItemBlobs(item);
    onEvictRef.current?.(item);
  }, []);

  const { shown, matchedIds } = useMemo(() => {
    const claimed = new Set<E>();
    const out: P[] = [];
    const matched = new Set<number>();
    for (const slot of list) {
      const e = entries?.find((x) => !claimed.has(x) && matchesRef.current(x, slot.item));
      if (e === undefined) {
        out.push(slot.item);
      } else {
        claimed.add(e);
        matched.add(slot.id);
      }
    }
    return { shown: out, matchedIds: matched };
  }, [list, entries]);

  // Revoke blob URLs as soon as each sent item is matched; evict the whole burst once every
  // item in it is sent & matched so an earlier item's entry can't be claimed by a later send.
  useEffect(() => {
    if (!list.length) return;
    const allDone = list.every((s) => s.status === "sent" && matchedIds.has(s.id));
    if (allDone) {
      for (const s of list) {
        if (!s.revoked) evictItem(s.item);
      }
      setState((prev) => (prev.key === key ? { key, list: [] } : prev));
      return;
    }
    const newlyMatched = list.filter((s) => s.status === "sent" && !s.revoked && matchedIds.has(s.id));
    if (!newlyMatched.length) return;
    const doneIds = new Set(newlyMatched.map((s) => s.id));
    for (const s of newlyMatched) evictItem(s.item);
    setState((prev) =>
      prev.key === key ? { key, list: prev.list.map((s) => (doneIds.has(s.id) ? { ...s, revoked: true } : s)) } : prev,
    );
  }, [key, list, matchedIds, evictItem]);

  // Revoke any remaining un-revoked blob URLs when switching keys or unmounting.
  useEffect(() => {
    return () => {
      for (const s of listRef.current) {
        if (!s.revoked) evictItem(s.item);
      }
    };
  }, [key, evictItem]);

  const send = useCallback(
    async (p: P, call: () => Promise<unknown>, onFail: (e: string) => void) => {
      const id = ++seq.current;
      setState((s) => ({ key, list: [...(s.key === key ? s.list : []), { id, item: p, status: "sending" }] }));
      try {
        await call();
        setState((s) =>
          s.key === key ? { key, list: s.list.map((x) => (x.id === id ? { ...x, status: "sent" } : x)) } : s,
        );
      } catch (e) {
        // Failed send: remove from pending without revoking blobs so onFail can restore previews.
        setState((s) => (s.key === key ? { key, list: s.list.filter((x) => x.id !== id) } : s));
        onFail(toLoadError(e).message);
        throw e;
      }
    },
    [key],
  );
  return { shown, send };
}
