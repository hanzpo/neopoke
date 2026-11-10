import { CaretDown, ChatsCircle, DotsThree, FunnelSimple, Kanban, Key, Lightning, MagnifyingGlass, NotePencil, SignOut, X } from "@phosphor-icons/react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import type { Api, Host, Task } from "./api.ts";
import { HOSTS } from "./hosts.tsx";
import type { Auth } from "./auth.ts";
import { BoardView } from "./Board.tsx";
import { Chat } from "./Chat.tsx";
import { LoginsView } from "./Logins.tsx";
import mark from "./logo-mark.svg";
import { NewTask } from "./NewTask.tsx";
import { QuickJobsView } from "./QuickJobs.tsx";
import { TaskPanel } from "./TaskPanel.tsx";
import { IconButton, Menu, MenuItem, usePoll, usePresence, type HiddenControls } from "./ui.tsx";
import { UsageCard } from "./UsageCard.tsx";

type View = "board" | "quick" | "chat" | "logins";
const VIEWS: View[] = ["board", "quick", "chat", "logins"];
const TITLES: Record<View, string> = { board: "Board", quick: "Quick jobs", chat: "Chat", logins: "Logins" };
const ICONS: Record<View, (size: number, on?: boolean) => ReactNode> = {
  board: (s, on) => <Kanban size={s} weight={on ? "fill" : "regular"} />,
  quick: (s, on) => <Lightning size={s} weight={on ? "fill" : "regular"} />,
  chat: (s, on) => <ChatsCircle size={s} weight={on ? "fill" : "regular"} />,
  logins: (s, on) => <Key size={s} weight={on ? "fill" : "regular"} />,
};
type HostFilter = "all" | Host;

/** The signed-in app: sidebar (or the phone tab bar), the current view or an open task, and the new-task dialog. */
export function Shell({ api, auth, onExpired }: { api: Api; auth: Auth | null; onExpired: () => void }) {
  const { data: tasks, error, refresh } = usePoll(() => api.tasks(), 3000, "tasks");
  const { data: usage } = usePoll(() => api.usage(), 60_000, "usage");
  const { data: agents } = usePoll(() => api.agents(), 600_000, "agents");
  const names = Object.fromEntries((agents ?? []).map((a) => [a.id, a.name]));
  const params = new URLSearchParams(location.search);
  const [view, setView] = useState<View>(VIEWS.find((v) => v === params.get("view")) ?? "board");
  // Polled everywhere so the tab can say when Duo is waiting on a passcode; fast while a login runs.
  const [loginsFast, setLoginsFast] = useState(false);
  const logins = usePoll(() => api.logins(), loginsFast ? 1000 : view === "logins" ? 4000 : 10_000, "logins");
  const loginRunning = !!logins.data?.live?.running || !!logins.data?.sites.some((s) => s.running);
  useEffect(() => setLoginsFast(loginRunning), [loginRunning]);
  const codeWanted = logins.data?.sites.filter((s) => s.waitingForCode).length ?? 0;
  const [showHidden, setShowHidden] = useState(() => {
    try {
      return localStorage.getItem("agents-show-hidden") === "1";
    } catch {
      return false;
    }
  });
  useEffect(() => {
    try {
      localStorage.setItem("agents-show-hidden", showHidden ? "1" : "0");
    } catch {}
  }, [showHidden]);
  const [open, setOpen] = useState<number | null>(Number(params.get("task")) || null);
  const [query, setQuery] = useState("");
  const [filtering, setFiltering] = useState(false);
  const [host, setHost] = useState<HostFilter>("all");
  const [creating, setCreating] = useState(false);
  const search = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (error === "auth" || logins.error === "auth") onExpired();
  }, [error, logins.error, onExpired]);
  useEffect(() => {
    const u = new URL(location.href);
    if (open) u.searchParams.set("task", String(open));
    else u.searchParams.delete("task");
    if (view !== "board") u.searchParams.set("view", view);
    else u.searchParams.delete("view");
    // The chat keeps its channel in the URL itself; it means nothing anywhere else.
    if (view !== "chat") u.searchParams.delete("channel");
    history.replaceState(history.state, "", u);
  }, [open, view]);
  // Opening a task is a history entry, so the browser's back button and the phone's
  // swipe-back close it instead of leaving the board.
  const openTask = (id: number | null) => {
    if (id === null) return closeTask();
    if (open === null) history.pushState({ task: id }, "");
    setOpen(id);
  };
  const closeTask = () => {
    if (history.state?.task) history.back();
    else setOpen(null);
  };
  const go = (v: View) => {
    if (open !== null) closeTask();
    setView(v);
  };
  // The link handler below is registered once; it reaches the current openTask through this.
  const openRef = useRef(openTask);
  openRef.current = openTask;
  useEffect(() => {
    // neo's relays in the chat end with a link to the task; open it here, not in a new tab.
    const click = (e: MouseEvent) => {
      const a = e.target instanceof Element ? e.target.closest("a") : null;
      if (!a || e.metaKey || e.ctrlKey || e.shiftKey) return;
      const u = new URL(a.href, location.href);
      const id = Number(u.searchParams.get("task"));
      if (!id || (u.origin !== location.origin && u.hostname !== "agents.hanzpo.com")) return;
      e.preventDefault();
      openRef.current(id);
    };
    addEventListener("click", click, true);
    return () => removeEventListener("click", click, true);
  }, []);
  useEffect(() => {
    const pop = (e: PopStateEvent) => setOpen(Number(e.state?.task) || null);
    addEventListener("popstate", pop);
    return () => removeEventListener("popstate", pop);
  }, []);
  useEffect(() => {
    // On a phone the tab bar would ride up on the keyboard; tuck it away while typing.
    const field = (t: EventTarget | null) => t instanceof HTMLElement && /^(TEXTAREA|INPUT)$/.test(t.tagName);
    const on = (e: FocusEvent) => document.body.classList.toggle("typing", field(e.target));
    const off = () => document.body.classList.remove("typing");
    addEventListener("focusin", on);
    addEventListener("focusout", off);
    return () => {
      removeEventListener("focusin", on);
      removeEventListener("focusout", off);
    };
  }, []);
  useEffect(() => {
    const k = (e: KeyboardEvent) => {
      const typing = e.target instanceof HTMLElement && /^(TEXTAREA|INPUT|SELECT)$/.test(e.target.tagName);
      if (typing || e.metaKey || e.ctrlKey || e.altKey) return;
      if (e.key === "c") (e.preventDefault(), setCreating(true));
      if (e.key === "/") (e.preventDefault(), setFiltering(true));
      if (e.key === "g") setView((v) => VIEWS[(VIEWS.indexOf(v) + 1) % VIEWS.length]!);
    };
    addEventListener("keydown", k);
    return () => removeEventListener("keydown", k);
  }, []);

  const q = query.trim().toLowerCase();
  const matches = (t: Task) =>
    (!q || `${t.id} ${t.title ?? ""} ${t.goal} ${t.cwd ?? ""}`.toLowerCase().includes(q)) &&
    (host === "all" || t.kind === "ephemeral" || t.host === host);
  const all = tasks ?? [];
  const visible = (t: Task) => showHidden || !t.hidden;
  const durable = all.filter((t) => t.kind === "durable" && matches(t) && visible(t));
  const quick = all.filter((t) => t.kind === "ephemeral" && matches(t) && visible(t));
  const hiddenControls = (kind: Task["kind"]): HiddenControls => ({
    showHidden,
    toggle: () => setShowHidden(!showHidden),
    count: all.filter((t) => t.kind === kind && t.hidden).length,
    hideAll: () => void api.hideFinished(kind).then(refresh, () => {}),
  });
  const count = (pred: (t: Task) => boolean) => all.filter(pred).length;
  const stats = { blocked: count((t) => t.kind === "durable" && t.status === "blocked") };
  const quickBlocked = count((t) => t.kind === "ephemeral" && t.status === "blocked");
  const quickLive = count((t) => t.kind === "ephemeral" && (t.status === "running" || t.status === "queued" || t.status === "blocked"));
  useEffect(() => {
    const waiting = stats.blocked + quickBlocked + codeWanted;
    document.title = waiting ? `(${waiting}) Agents` : "Agents";
  }, [stats.blocked, quickBlocked, codeWanted]);
  const problem = error ?? (view === "logins" ? logins.error : null);
  const current = all.find((t) => t.id === open) ?? null;
  const modal = usePresence(creating);
  const badges: Record<View, { n?: number; warn?: boolean }> = {
    board: { n: stats.blocked || undefined, warn: true },
    quick: { n: quickBlocked || quickLive || undefined, warn: quickBlocked > 0 },
    chat: {},
    logins: { n: codeWanted || undefined, warn: true },
  };
  const signOut = () => {
    auth?.signOut();
    location.reload();
  };
  const findTasks = () => {
    if (open !== null) closeTask();
    if (view !== "board" && view !== "quick") setView("board");
    setFiltering(true);
  };
  const more = (
    <Menu
      align="end"
      button={(_o, toggle) => (
        <IconButton label="More" className="mobile-only" onClick={toggle}>
          <DotsThree size={18} weight="bold" />
        </IconButton>
      )}
    >
      {() => <MenuItem icon={<SignOut size={14} />} label="Sign out" onClick={signOut} />}
    </Menu>
  );

  return (
    <div className={`shell ${current ? "has-task" : ""}`}>
      <aside className="sidebar">
        <div className="sidebar-top">
          <Menu
            button={(o, toggle) => (
              <button className={`workspace ${o ? "on" : ""}`} onClick={toggle}>
                <img src={mark} alt="" className="mark" />
                <span className="workspace-name">Agents</span>
                <CaretDown size={10} weight="bold" />
              </button>
            )}
          >
            {() => <MenuItem icon={<SignOut size={14} />} label="Sign out" onClick={signOut} />}
          </Menu>
          <IconButton label="Filter tasks (/)" onClick={findTasks}>
            <MagnifyingGlass size={15} />
          </IconButton>
          <IconButton label="New task (C)" className="compose" onClick={() => setCreating(true)}>
            <NotePencil size={15} />
          </IconButton>
        </div>
        <nav className="nav">
          {VIEWS.map((v) => (
            <button key={v} className={`nav-item ${view === v ? "on" : ""}`} onClick={() => go(v)} aria-current={view === v ? "page" : undefined}>
              {ICONS[v](15)}
              <span>{TITLES[v]}</span>
              {badges[v].n !== undefined && <span className={`nav-badge ${badges[v].warn ? "warn" : ""}`}>{badges[v].n}</span>}
            </button>
          ))}
        </nav>
        <div className="sidebar-foot">
          <UsageCard usage={usage} names={names} />
        </div>
      </aside>

      <main className="main">
        {problem && problem !== "auth" && <div className="banner">{problem}</div>}
        {current ? (
          <TaskPanel api={api} task={current} onClose={closeTask} onChanged={refresh} />
        ) : view === "chat" ? (
          <Chat api={api} extra={more} />
        ) : (
          <>
            <header className="view-head">
              <h1 className="view-title">{TITLES[view]}</h1>
              {view === "board" && (
                <div className="tabs host-filter" role="group" aria-label="Host">
                  {[{ id: "all" as const, name: "All hosts" }, ...HOSTS].map((h) => (
                    <button key={h.id} className={host === h.id ? "on" : ""} onClick={() => setHost(h.id)}>
                      {h.name}
                    </button>
                  ))}
                </div>
              )}
              <span className="grow" />
              {(view === "board" || view === "quick") &&
                (filtering || query ? (
                  <label className="search">
                    <FunnelSimple size={14} />
                    <input
                      ref={search}
                      autoFocus
                      value={query}
                      onChange={(e) => setQuery(e.target.value)}
                      onBlur={() => setFiltering(false)}
                      placeholder="Filter"
                      onKeyDown={(e) => e.key === "Escape" && (setQuery(""), e.currentTarget.blur())}
                    />
                    {query && (
                      <IconButton label="Clear filter" className="small" onMouseDown={(e) => e.preventDefault()} onClick={() => (setQuery(""), setFiltering(false))}>
                        <X size={12} />
                      </IconButton>
                    )}
                  </label>
                ) : (
                  <button className="btn btn-subtle" onClick={() => setFiltering(true)} title="Filter (/)">
                    <FunnelSimple size={14} />
                    Filter
                  </button>
                ))}
              {more}
            </header>
            <div className={`view-body view-${view}`} key={view}>
              {view === "board" ? (
                <BoardView
                  tasks={durable}
                  loaded={!!tasks}
                  failed={!!error}
                  filtered={!!q}
                  onOpen={openTask}
                  onNew={() => setCreating(true)}
                  usage={usage}
                  names={names}
                  hidden={hiddenControls("durable")}
                />
              ) : view === "quick" ? (
                <QuickJobsView tasks={quick} loaded={!!tasks} filtered={!!q} onOpen={openTask} hidden={hiddenControls("ephemeral")} />
              ) : (
                <LoginsView api={api} data={logins.data} error={logins.error} refresh={logins.refresh} />
              )}
            </div>
          </>
        )}
      </main>

      <nav className="tabbar" aria-label="Sections">
        <div className="tabbar-tabs">
          {VIEWS.map((v) => (
            <button
              key={v}
              className={view === v ? "on" : ""}
              onClick={() => go(v)}
              aria-current={view === v ? "page" : undefined}
              aria-label={TITLES[v]}
            >
              {ICONS[v](22, view === v)}
              {badges[v].n !== undefined && <span className={`tab-badge ${badges[v].warn ? "warn" : ""}`}>{badges[v].n}</span>}
            </button>
          ))}
        </div>
        <button className="tabbar-compose" onClick={() => setCreating(true)} aria-label="New task">
          <NotePencil size={22} />
        </button>
      </nav>

      {modal.value && (
        <NewTask
          leaving={modal.leaving}
          api={api}
          onClose={() => setCreating(false)}
          onCreated={(t) => {
            setCreating(false);
            refresh();
            openTask(t.id);
          }}
        />
      )}
    </div>
  );
}
