import { useCallback, useEffect, useMemo, useReducer, useRef, useState, useSyncExternalStore } from "react";
import { AuthError, type Api, type Pushed, type Task } from "./api.ts";

export type LiveStatus = "idle" | "connecting" | "connected" | "backoff" | "expired";

/** External store for live agent output lines so high-frequency SSE `line` events only
 *  re-render the individual card subscribed to that task id, never Shell or CanvasView. */
export interface LineStore {
  get: (id: number) => string | undefined;
  subscribe: (id: number, listener: () => void) => () => void;
  set: (id: number, line: string) => void;
  clear: () => void;
}

export function createLineStore(): LineStore {
  const values = new Map<number, string>();
  const listeners = new Map<number, Set<() => void>>();
  const notify = (id: number) => {
    const set = listeners.get(id);
    if (set) for (const fn of set) fn();
  };
  return {
    get: (id) => values.get(id),
    subscribe: (id, fn) => {
      let set = listeners.get(id);
      if (!set) listeners.set(id, (set = new Set()));
      set.add(fn);
      return () => {
        set!.delete(fn);
        if (set!.size === 0) listeners.delete(id);
      };
    },
    set: (id, line) => {
      if (values.get(id) === line) return;
      values.set(id, line);
      notify(id);
    },
    clear: () => {
      const ids = [...values.keys()];
      values.clear();
      for (const id of ids) notify(id);
    },
  };
}

export function useLiveLine(store: LineStore, id: number): string | undefined {
  const subscribe = useCallback((listener: () => void) => store.subscribe(id, listener), [store, id]);
  const snapshot = useCallback(() => store.get(id), [store, id]);
  return useSyncExternalStore(subscribe, snapshot);
}

export interface Live {
  status: LiveStatus;
  /** the daemon is pushing changes; polls can slow down */
  connected: boolean;
  /** tasks changed since the last full list, by id */
  patches: Map<number, Task>;
  /** external store for each running agent's latest line of output */
  lines: LineStore;
  /** bumps when to do.md changes */
  todos: number;
  /** bumps when any note changes */
  notes: number;
  /** bumps when projects change */
  projects: number;
  /** the stream said the sign-in expired */
  expired: boolean;
  /** bumps on every (re)connect; refetch then, since changes while away weren't sent */
  epoch: number;
  /** current patch revision; pass to `prunePatches` after a full `api.tasks()` snapshot resolves */
  patchRev: () => number;
  /** drop patches captured at or before `rev` once a full task snapshot has resolved */
  prunePatches: (rev: number) => void;
}

type StampedPatch = { task: Task; rev: number };

type State = {
  api: Api;
  status: LiveStatus;
  stamped: Map<number, StampedPatch>;
  rev: number;
  todos: number;
  notes: number;
  projects: number;
  epoch: number;
  attempt: number;
};

type Action =
  | { type: "reset"; api: Api }
  | { type: "connecting" }
  | { type: "pushed"; event: Pushed }
  | { type: "backoff" }
  | { type: "idle" }
  | { type: "expired" }
  | { type: "prune"; beforeRev: number };

function init(api: Api): State {
  return { api, status: "idle", stamped: new Map(), rev: 0, todos: 0, notes: 0, projects: 0, epoch: 0, attempt: 0 };
}

function reduce(s: State, a: Action): State {
  switch (a.type) {
    case "reset":
      return init(a.api);
    case "connecting":
      return s.status === "expired" ? s : { ...s, status: "connecting" };
    case "idle":
      return s.status === "expired" ? s : { ...s, status: "idle" };
    case "backoff":
      return s.status === "expired" ? s : { ...s, status: "backoff", attempt: s.attempt + 1 };
    case "expired":
      return { ...s, status: "expired" };
    case "prune": {
      let changed = false;
      const next = new Map<number, StampedPatch>();
      for (const [id, entry] of s.stamped) {
        if (entry.rev > a.beforeRev) next.set(id, entry);
        else changed = true;
      }
      return changed ? { ...s, stamped: next } : s;
    }
    case "pushed": {
      const p = a.event;
      const base: State = s.status === "connected" && s.attempt === 0 ? s : { ...s, status: "connected", attempt: 0 };
      if (p.type === "hello") return { ...base, epoch: base.epoch + 1 };
      if (p.type === "tasks") {
        let rev = base.rev;
        const next = new Map(base.stamped);
        for (const t of p.tasks) next.set(t.id, { task: t, rev: ++rev });
        return { ...base, rev, stamped: next };
      }
      if (p.type === "todos") return { ...base, todos: base.todos + 1 };
      if (p.type === "notes") return { ...base, notes: base.notes + 1 };
      if (p.type === "projects") return { ...base, projects: base.projects + 1 };
      return base;
    }
  }
}

/** One stream from the daemon for the whole page; reconnects with backoff while the tab is visible. */
export function useLive(api: Api): Live {
  const [state, dispatch] = useReducer(reduce, api, init);
  const [visible, setVisible] = useState(() => !document.hidden);
  const linesRef = useRef<LineStore | null>(null);
  if (!linesRef.current) linesRef.current = createLineStore();
  const revRef = useRef(0);
  revRef.current = state.rev;
  const attemptRef = useRef(0);

  // Reset connection/expired state if `api` changes (e.g. fresh auth token).
  useEffect(() => {
    if (state.api !== api) {
      attemptRef.current = 0;
      linesRef.current?.clear();
      dispatch({ type: "reset", api });
    }
  }, [api, state.api]);

  useEffect(() => {
    const v = () => setVisible(!document.hidden);
    document.addEventListener("visibilitychange", v);
    return () => document.removeEventListener("visibilitychange", v);
  }, []);

  const expired = state.status === "expired";

  useEffect(() => {
    if (!visible) {
      dispatch({ type: "idle" });
      return;
    }
    if (expired) return;
    const ctl = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const open = () => {
      if (ctl.signal.aborted) return;
      let authFailed = false;
      dispatch({ type: "connecting" });
      api
        .stream((p) => {
          attemptRef.current = 0;
          if (p.type === "line") {
            linesRef.current!.set(p.id, p.line);
            return;
          }
          dispatch({ type: "pushed", event: p });
        }, ctl.signal)
        .catch((e) => {
          if (e instanceof AuthError) {
            authFailed = true;
            dispatch({ type: "expired" });
          }
        })
        .finally(() => {
          if (ctl.signal.aborted || authFailed) return;
          dispatch({ type: "backoff" });
          const wait = Math.min(30_000, 1000 * 2 ** attemptRef.current++);
          timer = setTimeout(open, wait);
        });
    };
    open();
    return () => {
      ctl.abort();
      clearTimeout(timer);
    };
  }, [api, visible, expired]);

  const patches = useMemo(() => {
    const out = new Map<number, Task>();
    for (const [id, entry] of state.stamped) out.set(id, entry.task);
    return out;
  }, [state.stamped]);

  const patchRev = useCallback(() => revRef.current, []);
  const prunePatches = useCallback((beforeRev: number) => dispatch({ type: "prune", beforeRev }), []);

  return {
    status: state.status,
    connected: state.status === "connected",
    patches,
    lines: linesRef.current,
    todos: state.todos,
    notes: state.notes,
    projects: state.projects,
    expired,
    epoch: state.epoch,
    patchRev,
    prunePatches,
  };
}

/** The polled task list with the stream's newer copies laid over it. */
export function useMergedTasks(polled: Task[] | null, patches: Map<number, Task>): Task[] | null {
  return useMemo(() => {
    if (!polled) return null;
    const byId = new Map(polled.map((t) => [t.id, t]));
    for (const [id, t] of patches) byId.set(id, t);
    return [...byId.values()].sort((a, b) => b.id - a.id);
  }, [polled, patches]);
}
