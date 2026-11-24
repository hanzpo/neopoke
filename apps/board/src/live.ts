import { useEffect, useMemo, useRef, useState } from "react";
import { AuthError, type Api, type Task } from "./api.ts";

export interface Live {
  /** the daemon is pushing changes; polls can slow down */
  connected: boolean;
  /** tasks changed since the last full list, by id */
  patches: Map<number, Task>;
  /** each running agent's latest line of output */
  lines: Map<number, string>;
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
}

/** One stream from the daemon for the whole page; reconnects with backoff while the tab is visible. */
export function useLive(api: Api): Live {
  const [connected, setConnected] = useState(false);
  const [patches, setPatches] = useState<Map<number, Task>>(() => new Map());
  const [lines, setLines] = useState<Map<number, string>>(() => new Map());
  const [todos, setTodos] = useState(0);
  const [notes, setNotes] = useState(0);
  const [projects, setProjects] = useState(0);
  const [expired, setExpired] = useState(false);
  const [epoch, setEpoch] = useState(0);
  const [visible, setVisible] = useState(() => !document.hidden);
  const retry = useRef(0);

  useEffect(() => {
    const v = () => setVisible(!document.hidden);
    document.addEventListener("visibilitychange", v);
    return () => document.removeEventListener("visibilitychange", v);
  }, []);

  useEffect(() => {
    if (!visible || expired) return;
    const ctl = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const open = () => {
      api
        .stream((p) => {
          retry.current = 0;
          setConnected(true);
          if (p.type === "hello") {
            setPatches(new Map());
            setEpoch((n) => n + 1);
          } else if (p.type === "tasks") {
            setPatches((m) => {
              const next = new Map(m);
              for (const t of p.tasks) next.set(t.id, t);
              return next;
            });
          } else if (p.type === "line") {
            setLines((m) => (m.get(p.id) === p.line ? m : new Map(m).set(p.id, p.line)));
          } else if (p.type === "todos") {
            setTodos((n) => n + 1);
          } else if (p.type === "notes") {
            setNotes((n) => n + 1);
          } else if (p.type === "projects") {
            setProjects((n) => n + 1);
          }
        }, ctl.signal)
        .catch((e) => {
          if (e instanceof AuthError) setExpired(true);
        })
        .finally(() => {
          if (ctl.signal.aborted) return;
          setConnected(false);
          setPatches(new Map());
          const wait = Math.min(30_000, 1000 * 2 ** retry.current++);
          timer = setTimeout(open, wait);
        });
    };
    open();
    return () => {
      ctl.abort();
      clearTimeout(timer);
      setConnected(false);
    };
  }, [api, visible, expired]);

  return { connected, patches, lines, todos, notes, projects, expired, epoch };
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
