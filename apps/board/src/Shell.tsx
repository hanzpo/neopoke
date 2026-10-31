import { ChatsCircle, Kanban, Key, Lightning, MagnifyingGlass, Plus, SignOut, X } from "@phosphor-icons/react";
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
import { Button, IconButton, useIndicator, usePoll, usePresence, type HiddenControls } from "./ui.tsx";
import { UsageCard } from "./UsageCard.tsx";

type View = "board" | "quick" | "chat" | "logins";
const VIEWS: View[] = ["board", "quick", "chat", "logins"];
const TITLES: Record<View, string> = { board: "Board", quick: "Quick jobs", chat: "Chat", logins: "Logins" };
type HostFilter = "all" | Host;

/** The signed-in app: sidebar (or the phone tab bar), toolbar, the current view, and overlays. */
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
      if (e.key === "/") (e.preventDefault(), search.current?.focus());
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
  // Overlays stay mounted for a beat after closing so they can animate out.
  const panel = usePresence(current);
  const modal = usePresence(creating);
  const navRef = useIndicator<HTMLElement>(view);
  const tabbarRef = useIndicator<HTMLElement>(view);
  const hostRef = useIndicator<HTMLDivElement>(`${host}-${view}`);

  return (
    <div className="shell">
      <aside className="sidebar">
        <div className="workspace">
          <img src={mark} alt="" className="mark" />
          <div>
            <div className="workspace-name">Agents</div>
            <div className="workspace-sub">neo · hanzpo.com</div>
          </div>
        </div>
        <nav className="nav has-ind" ref={navRef}>
          <NavItem
            icon={<Kanban size={18} />}
            label="Board"
            active={view === "board"}
            onClick={() => setView("board")}
            badge={stats.blocked || undefined}
            badgeTone="warn"
          />
          <NavItem
            icon={<Lightning size={18} />}
            label="Quick jobs"
            active={view === "quick"}
            onClick={() => setView("quick")}
            badge={quickBlocked || quickLive || undefined}
            badgeTone={quickBlocked ? "warn" : undefined}
          />
          <NavItem icon={<ChatsCircle size={18} />} label="Chat" active={view === "chat"} onClick={() => setView("chat")} />
          <NavItem
            icon={<Key size={18} />}
            label="Logins"
            active={view === "logins"}
            onClick={() => setView("logins")}
            badge={codeWanted || undefined}
            badgeTone="warn"
          />
        </nav>
        <div className="sidebar-foot">
          <UsageCard usage={usage} names={names} />
          <button
            className="nav-item"
            onClick={() => {
              auth?.signOut();
              location.reload();
            }}
          >
            <SignOut size={18} />
            Sign out
          </button>
        </div>
      </aside>

      <div className="main">
        <header className="toolbar">
          <img src={mark} alt="" className="mark mobile-only-inline" />
          <h1 className="page-title">{TITLES[view]}</h1>
          {(view === "board" || view === "quick") && (
            <label className="search">
              <MagnifyingGlass size={16} />
              <input
                ref={search}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Filter tasks"
                onKeyDown={(e) => e.key === "Escape" && (setQuery(""), e.currentTarget.blur())}
              />
              {query ? (
                <IconButton label="Clear filter" className="small" onClick={() => setQuery("")}>
                  <X size={14} />
                </IconButton>
              ) : (
                <kbd>/</kbd>
              )}
            </label>
          )}
          {view === "board" && (
            <div className="segmented host-filter has-ind" role="group" aria-label="Host" ref={hostRef}>
              {[{ id: "all" as const, name: "All hosts" }, ...HOSTS].map((h) => (
                <button key={h.id} className={host === h.id ? "on" : ""} onClick={() => setHost(h.id)}>
                  {h.name}
                </button>
              ))}
            </div>
          )}
          <IconButton
            label="Sign out"
            className="mobile-only signout-mobile"
            onClick={() => {
              auth?.signOut();
              location.reload();
            }}
          >
            <SignOut size={18} />
          </IconButton>
          <Button variant="primary" className="toolbar-new" onClick={() => setCreating(true)} title="New task (C)" aria-label="New task">
            <Plus size={16} weight="bold" />
            <span className="btn-label">New task</span>
          </Button>
        </header>

        {problem && problem !== "auth" && <div className="banner">{problem}</div>}

        {/* Keyed by view so each switch replays the content's fade-up. */}
        <div className="content" key={view}>
          {view === "board" ? (
            <BoardView
              tasks={durable}
              all={all}
              loaded={!!tasks}
              failed={!!error}
              filtered={!!q}
              open={open}
              onOpen={openTask}
              usage={usage}
              names={names}
              hidden={hiddenControls("durable")}
            />
          ) : view === "quick" ? (
            <QuickJobsView
              tasks={quick}
              loaded={!!tasks}
              filtered={!!q}
              open={open}
              onOpen={openTask}
              hidden={hiddenControls("ephemeral")}
            />
          ) : view === "logins" ? (
            <LoginsView api={api} data={logins.data} error={logins.error} refresh={logins.refresh} />
          ) : (
            <Chat api={api} />
          )}
        </div>
      </div>

      <nav className="tabbar has-ind" aria-label="Sections" ref={tabbarRef}>
        <button
          className={view === "board" ? "on" : ""}
          onClick={() => setView("board")}
          aria-current={view === "board" ? "page" : undefined}
        >
          <Kanban size={22} weight={view === "board" ? "fill" : "regular"} />
          Board
          {stats.blocked > 0 && <span className="tab-badge warn">{stats.blocked}</span>}
        </button>
        <button
          className={view === "quick" ? "on" : ""}
          onClick={() => setView("quick")}
          aria-current={view === "quick" ? "page" : undefined}
        >
          <Lightning size={22} weight={view === "quick" ? "fill" : "regular"} />
          Quick jobs
          {quickBlocked > 0 && <span className="tab-badge warn">{quickBlocked}</span>}
        </button>
        <button className={view === "chat" ? "on" : ""} onClick={() => setView("chat")} aria-current={view === "chat" ? "page" : undefined}>
          <ChatsCircle size={22} weight={view === "chat" ? "fill" : "regular"} />
          Chat
        </button>
        <button
          className={view === "logins" ? "on" : ""}
          onClick={() => setView("logins")}
          aria-current={view === "logins" ? "page" : undefined}
        >
          <Key size={22} weight={view === "logins" ? "fill" : "regular"} />
          Logins
          {codeWanted > 0 && <span className="tab-badge warn">{codeWanted}</span>}
        </button>
      </nav>

      {panel.value && (
        <>
          <div className={`scrim ${panel.leaving ? "leaving" : ""}`} onClick={closeTask} />
          <TaskPanel api={api} task={panel.value} leaving={panel.leaving} onClose={closeTask} onChanged={refresh} />
        </>
      )}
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

function NavItem(p: { icon: ReactNode; label: string; active: boolean; onClick: () => void; badge?: number; badgeTone?: "warn" }) {
  return (
    <button className={`nav-item ${p.active ? "on" : ""}`} onClick={p.onClick} aria-current={p.active ? "page" : undefined}>
      {p.icon}
      {p.label}
      {p.badge !== undefined && <span className={`nav-badge ${p.badgeTone ?? ""}`}>{p.badge}</span>}
    </button>
  );
}
