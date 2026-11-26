import {
  Briefcase,
  CaretDown,
  House,
  SidebarSimple,
  ChatsCircle,
  CheckCircle,
  DotsThree,
  FileText,
  FolderSimple,
  FunnelSimple,
  GearSix,
  Globe,
  Lightning,
  MagnifyingGlass,
  NotePencil,
  Robot,
  Rss,
  SignOut,
  Timer,
  X,
} from "@phosphor-icons/react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import type { Api, Host, Task } from "./api.ts";
import type { Auth } from "./auth.ts";
import { AgentsView, type AgentsMode } from "./Agents.tsx";
import { Chat } from "./Chat.tsx";
import { FocusBadge, FocusClock, FocusView } from "./Focus.tsx";
import { JobsView } from "./Jobs.tsx";
import { useLive, useMergedTasks } from "./live.ts";
import { BrowsersView } from "./Browsers.tsx";
import { ReaderView } from "./Reader.tsx";
import mark from "./logo-mark.svg";
import { NewTask } from "./NewTask.tsx";
import { NotesView } from "./Notes.tsx";
import { Palette } from "./Palette.tsx";
import { ProjectsView } from "./Projects.tsx";
import { TaskPanel } from "./TaskPanel.tsx";
import { TasksView } from "./Tasks.tsx";
import { ListView } from "./List.tsx";
import { TodayView } from "./Today.tsx";
import { IconButton, Menu, MenuItem, Resizer, toast, Toaster, usePresence, widthVars, type HiddenControls } from "./ui.tsx";
import { toLoadError, useHotkey, useResource, useStored } from "./hooks.ts";
import { setPrefs, usePrefs } from "./prefs.ts";
import { SettingsDialog } from "./Settings.tsx";
import { UsageCard } from "./UsageCard.tsx";

export type View = "home" | "agents" | "projects" | "todos" | "focus" | "notes" | "reader" | "chat" | "jobs" | "quick" | "browsers";
const VIEWS: View[] = ["home", "agents", "projects", "todos", "focus", "notes", "reader", "chat", "jobs", "quick", "browsers"];
/** In the sidebar itself; the rest sit under More. */
const MAIN: View[] = ["home", "agents", "projects", "todos", "focus", "notes", "reader", "chat", "jobs"];
const EXTRA: View[] = VIEWS.filter((v) => !MAIN.includes(v));
export const TITLES: Record<View, string> = {
  home: "Home",
  agents: "Agents",
  projects: "Projects",
  todos: "To-dos",
  focus: "Focus",
  notes: "Notes",
  reader: "Reader",
  chat: "Chat",
  jobs: "Jobs",
  quick: "Quick jobs",
  browsers: "Browsers",
};
export const ICONS: Record<View, (size: number, on?: boolean) => ReactNode> = {
  home: (s, on) => <House size={s} weight={on ? "fill" : "regular"} />,
  agents: (s, on) => <Robot size={s} weight={on ? "fill" : "regular"} />,
  projects: (s, on) => <FolderSimple size={s} weight={on ? "fill" : "regular"} />,
  todos: (s, on) => <CheckCircle size={s} weight={on ? "fill" : "regular"} />,
  focus: (s, on) => <Timer size={s} weight={on ? "fill" : "regular"} />,
  notes: (s, on) => <FileText size={s} weight={on ? "fill" : "regular"} />,
  reader: (s, on) => <Rss size={s} weight={on ? "bold" : "regular"} />,
  chat: (s, on) => <ChatsCircle size={s} weight={on ? "fill" : "regular"} />,
  jobs: (s, on) => <Briefcase size={s} weight={on ? "fill" : "regular"} />,
  quick: (s, on) => <Lightning size={s} weight={on ? "fill" : "regular"} />,
  browsers: (s, on) => <Globe size={s} weight={on ? "fill" : "regular"} />,
};
const TABBAR: View[] = ["home", "agents", "todos", "chat"];
const MOBILE_MORE: View[] = VIEWS.filter((v) => !TABBAR.includes(v));
/** Pages that need the owner's own services (job boards, logins, Chrome, Miniflux); a cell has none of them. */
const CELL_HIDDEN: View[] = ["reader", "jobs", "browsers"];
export const PRODUCT = "HQ";
type HostFilter = "all" | Host;

function initialView(params: URLSearchParams): View {
  const v = params.get("view");
  return VIEWS.find((x) => x === v) ?? "home";
}

function initialMode(params: URLSearchParams): AgentsMode {
  const m = params.get("mode");
  if (m === "board" || m === "list" || m === "canvas" || m === "chats") return m;
  try {
    const saved = localStorage.getItem("agents-mode");
    if (saved === "board" || saved === "list" || saved === "canvas" || saved === "chats") return saved;
  } catch {}
  return "board";
}

/** The signed-in app: sidebar (or the phone tab bar), the current view or an open task, the new-task dialog and ⌘K. */
export function Shell({ api, auth, onExpired, cell = false }: { api: Api; auth: Auth | null; onExpired: () => void; cell?: boolean }) {
  const viewOk = (v: View) => !cell || !CELL_HIDDEN.includes(v);
  const main = MAIN.filter(viewOk);
  const extra = EXTRA.filter(viewOk);
  const mobileMore = MOBILE_MORE.filter(viewOk);
  const live = useLive(api);
  const { data: polled, error, refresh } = useResource(
    async (signal) => {
      const rev = live.patchRev();
      const data = await api.tasks(signal);
      live.prunePatches(rev);
      return data;
    },
    { key: "tasks", every: live.connected ? 30_000 : 3000 },
  );
  const tasks = useMergedTasks(polled, live.patches);
  const { data: usage } = useResource((signal) => api.usage(signal), { key: "usage", every: 60_000 });
  const { data: agents, refresh: refreshAgents } = useResource((signal) => api.agents(signal), { key: "agents", every: 600_000 });
  const { data: jobList } = useResource((signal) => api.jobs(signal), { key: "jobs-count", every: 60_000 });
  const reviewing = jobList?.jobs.filter((j) => j.stage === "review").length ?? 0;
  const [settings, setSettings] = useState(false);
  const prefs = usePrefs();
  const names = Object.fromEntries((agents ?? []).map((a) => [a.id, a.name]));
  const params = new URLSearchParams(location.search);
  const [view, setView] = useState<View>(() => initialView(params));
  const [mode, setMode] = useState<AgentsMode>(() => initialMode(params));
  useEffect(() => {
    try {
      localStorage.setItem("agents-mode", mode);
    } catch {}
  }, [mode]);
  const [note, setNote] = useState<string | null>(() => params.get("note"));
  const [project, setProject] = useState<string | null>(() => params.get("project"));
  // Polled everywhere so the tab can say when Duo is waiting on a passcode; fast while a login runs.
  const [loginsFast, setLoginsFast] = useState(false);
  const logins = useResource((signal) => api.logins(signal), { key: "logins", every: loginsFast ? 1000 : view === "browsers" ? 4000 : 10_000 });
  const loginRunning = !!logins.data?.live?.running || !!logins.data?.sites.some((s) => s.running);
  useEffect(() => setLoginsFast(loginRunning), [loginRunning]);
  const codeWanted = logins.data?.sites.filter((s) => s.waitingForCode).length ?? 0;
  const [showHidden, setShowHidden] = useStored("agents-shows-hidden", false);
  const [open, setOpen] = useState<number | null>(Number(params.get("task")) || null);
  const [chat, setChat] = useState<number | null>(Number(params.get("chat")) || null);
  const [query, setQuery] = useState("");
  const [filtering, setFiltering] = useState(false);
  const [host, setHost] = useState<HostFilter>("all");
  const [creating, setCreating] = useState<{ goal?: string; repo?: string; backlog?: boolean } | false>(false);
  const [palette, setPalette] = useState(false);

  useEffect(() => {
    if (live.epoch > 1) refresh();
  }, [live.epoch, refresh]);
  useEffect(() => {
    if (error?.kind === "auth" || logins.error?.kind === "auth" || live.expired) onExpired();
  }, [error, logins.error, live.expired, onExpired]);
  useEffect(() => {
    const u = new URL(location.href);
    if (open) u.searchParams.set("task", String(open));
    else u.searchParams.delete("task");
    if (view !== "home") u.searchParams.set("view", view);
    else u.searchParams.delete("view");
    if (view === "agents" && mode !== "board") u.searchParams.set("mode", mode);
    else u.searchParams.delete("mode");
    if (view === "agents" && mode === "chats" && chat) u.searchParams.set("chat", String(chat));
    else u.searchParams.delete("chat");
    if (view === "notes" && note) u.searchParams.set("note", note);
    else u.searchParams.delete("note");
    if (view === "projects" && project) u.searchParams.set("project", project);
    else u.searchParams.delete("project");
    // The chat keeps its channel in the URL itself; it means nothing anywhere else.
    if (view !== "chat") u.searchParams.delete("channel");
    if (view !== "jobs") u.searchParams.delete("job");
    if (view !== "browsers") u.searchParams.delete("tab");
    history.replaceState(history.state, "", u);
  }, [open, view, mode, note, project, chat]);
  // Opening a task is a history entry, so the browser's back button and the phone's
  // swipe-back close it instead of leaving the page.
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
  const openNote = (path: string) => {
    if (open !== null) closeTask();
    setNote(path);
    setView("notes");
  };
  const openProject = (repo: string) => {
    if (open !== null) closeTask();
    setProject(repo);
    setView("projects");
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
      if (!id || (u.origin !== location.origin && u.hostname !== "hq.hanzpo.com")) return;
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
    const field = (t: EventTarget | null) => t instanceof HTMLElement && (/^(TEXTAREA|INPUT)$/.test(t.tagName) || t.isContentEditable);
    const on = (e: FocusEvent) => document.body.classList.toggle("typing", field(e.target));
    const off = () => document.body.classList.remove("typing");
    addEventListener("focusin", on);
    addEventListener("focusout", off);
    return () => {
      removeEventListener("focusin", on);
      removeEventListener("focusout", off);
    };
  }, []);
  useHotkey("mod+,", () => setSettings(true));
  useHotkey("mod+\\", () => setPrefs((p) => ({ sidebar: !p.sidebar })));
  useHotkey("mod+k", () => setPalette((p) => !p));
  useHotkey("c", () => setCreating({}));
  useHotkey("/", () => setFiltering(true), open === null && view === "agents" && mode !== "chats");

  const q = query.trim().toLowerCase();
  const matches = (t: Task) =>
    (!q || `${t.id} ${t.title ?? ""} ${t.goal} ${t.repo ?? ""} ${t.cwd ?? ""}`.toLowerCase().includes(q)) &&
    (host === "all" || t.kind === "ephemeral" || t.host === host);
  const all = tasks ?? [];
  const visible = (t: Task) => showHidden || !t.hidden;
  const shown = all.filter((t) => matches(t) && visible(t));
  const hiddenControls: HiddenControls = {
    showHidden,
    toggle: () => setShowHidden(!showHidden),
    count: all.filter((t) => t.hidden && t.kind === "durable").length,
    hideAll: () => void api.hideFinished("durable").then(refresh, (e: unknown) => toast(toLoadError(e).message)),
  };
  const quickHidden: HiddenControls = {
    ...hiddenControls,
    count: all.filter((t) => t.hidden && t.kind === "ephemeral").length,
    hideAll: () => void api.hideFinished("ephemeral").then(refresh, (e: unknown) => toast(toLoadError(e).message)),
  };
  const waiting = all.filter((t) => t.status === "blocked").length;
  const waitingAgents = all.filter((t) => t.status === "blocked" && t.kind === "durable").length;
  const alerts = waiting + codeWanted;
  const title = alerts ? `(${alerts}) ${PRODUCT}` : PRODUCT;
  const problem = error ?? (view === "browsers" ? logins.error : null);
  const current = all.find((t) => t.id === open) ?? null;
  const modal = usePresence(creating);
  const badges: Partial<Record<View, { n?: number; warn?: boolean }>> = {
    agents: { n: waitingAgents || undefined, warn: true },
    quick: { n: waiting - waitingAgents || undefined, warn: true },
    browsers: { n: codeWanted || undefined, warn: true },
    jobs: { n: reviewing || undefined },
  };
  const signOut = () => {
    if (auth) auth.signOut();
    else location.href = "/";
  };
  const signOutLabel = auth ? "Sign out" : "Exit demo";
  const more = (
    <Menu
      align="end"
      button={(_o, toggle) => (
        <IconButton label="More" className="mobile-only" onClick={toggle}>
          <DotsThree size={18} weight="bold" />
        </IconButton>
      )}
    >
      {(close) => (
        <>
          <MenuItem icon={<MagnifyingGlass size={14} />} label="Search" onClick={() => (setPalette(true), close())} />
          {mobileMore.map((v) => (
            <MenuItem
              key={v}
              icon={ICONS[v](14)}
              label={TITLES[v]}
              hint={badges[v]?.n ? String(badges[v]?.n) : undefined}
              onClick={() => (go(v), close())}
            />
          ))}
          <MenuItem icon={<GearSix size={14} />} label="Settings" onClick={() => (setSettings(true), close())} />
          <MenuItem icon={<SignOut size={14} />} label={signOutLabel} onClick={signOut} />
        </>
      )}
    </Menu>
  );
  const filter =
    filtering || query ? (
      <label className="search">
        <FunnelSimple size={14} />
        <input
          autoFocus
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onBlur={() => setFiltering(false)}
          placeholder="Filter"
          onKeyDown={(e) => e.key === "Escape" && (setQuery(""), e.currentTarget.blur())}
        />
        {query && (
          <IconButton
            label="Clear filter"
            className="small"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => (setQuery(""), setFiltering(false))}
          >
            <X size={12} />
          </IconButton>
        )}
      </label>
    ) : (
      <button className="btn btn-subtle" onClick={() => setFiltering(true)} title="Filter (/)">
        <FunnelSimple size={14} />
        <span className="btn-label">Filter</span>
      </button>
    );

  return (
    <div
      className={`shell ${current ? "has-task" : ""} ${prefs.sidebar ? "" : "no-sidebar"} view-is-${view}`}
      style={widthVars(prefs.widths)}
    >
      <aside className="sidebar" inert={!prefs.sidebar}>
        <Resizer name="sidebar" edge="right" min={200} max={360} />
        <div className="sidebar-top">
          <Menu
            button={(o, toggle) => (
              <button className={`workspace ${o ? "on" : ""}`} onClick={toggle}>
                <img src={mark} alt="" className="mark" />
                <span className="workspace-name">{PRODUCT}</span>
                <CaretDown size={10} weight="bold" />
              </button>
            )}
          >
            {(close) => (
              <>
                {auth?.email && <div className="menu-account">{auth.email}</div>}
                <MenuItem icon={<GearSix size={14} />} label="Settings" hint="⌘," onClick={() => (close(), setSettings(true))} />
                <div className="menu-sep" />
                <MenuItem icon={<SignOut size={14} />} label={signOutLabel} onClick={signOut} />
              </>
            )}
          </Menu>
          <IconButton label="Hide sidebar (⌘\\)" onClick={() => setPrefs({ sidebar: false })}>
            <SidebarSimple size={15} />
          </IconButton>
          <IconButton label="Search (⌘K)" onClick={() => setPalette(true)}>
            <MagnifyingGlass size={15} />
          </IconButton>
          <IconButton label="New task (C)" className="compose" onClick={() => setCreating({})}>
            <NotePencil size={15} />
          </IconButton>
        </div>
        <nav className="nav">
          {main.map((v) => (
            <button
              key={v}
              className={`nav-item ${view === v ? "on" : ""}`}
              onClick={() => go(v)}
              aria-current={view === v ? "page" : undefined}
            >
              {ICONS[v](15)}
              <span>{TITLES[v]}</span>
              {badges[v]?.n !== undefined && <span className={`nav-badge ${badges[v]?.warn ? "warn" : ""}`}>{badges[v]?.n}</span>}
              {v === "focus" && view !== "focus" && <FocusBadge />}
            </button>
          ))}
          <Menu
            button={(o, toggle) => {
              const here = extra.includes(view);
              return (
                <button className={`nav-item ${here ? "on" : ""} ${o ? "open" : ""}`} onClick={toggle} aria-haspopup="menu">
                  {here ? ICONS[view](15) : <DotsThree size={15} weight="bold" />}
                  <span>{here ? TITLES[view] : "More"}</span>
                  {!here && extra.some((v) => badges[v]?.n) && (
                    <span className="nav-badge warn">{extra.reduce((n, v) => n + (badges[v]?.n ?? 0), 0)}</span>
                  )}
                </button>
              );
            }}
          >
            {(close) => (
              <>
                {extra.map((v) => (
                  <MenuItem
                    key={v}
                    icon={ICONS[v](14)}
                    label={TITLES[v]}
                    hint={badges[v]?.n ? String(badges[v]?.n) : undefined}
                    onClick={() => (close(), go(v))}
                  />
                ))}
                <MenuItem icon={<GearSix size={14} />} label="Settings" hint="⌘," onClick={() => (close(), setSettings(true))} />
              </>
            )}
          </Menu>
        </nav>
        <div className="sidebar-foot">
          <UsageCard usage={usage} names={names} main={agents?.find((a) => a.default)?.id} />
        </div>
      </aside>

      <main className="main">
        {!prefs.sidebar && (
          <IconButton label="Show sidebar (⌘\\)" className="sidebar-show" onClick={() => setPrefs({ sidebar: true })}>
            <SidebarSimple size={15} />
          </IconButton>
        )}
        {problem && problem.kind !== "auth" && (
          <div className="banner" role="alert">
            {problem.message}
          </div>
        )}
        {current ? (
          <TaskPanel key={current.id} api={api} task={current} onClose={closeTask} onChanged={refresh} onOpenProject={openProject} />
        ) : view === "chat" ? (
          <Chat api={api} extra={more} />
        ) : view === "projects" ? (
          <ProjectsView
            api={api}
            tasks={all}
            live={live.projects}
            selected={project}
            onSelect={setProject}
            onOpenTask={openTask}
            onNewTask={(opts) => setCreating(opts)}
            onTasksChanged={refresh}
            extra={more}
          />
        ) : view === "jobs" ? (
          <JobsView
            api={api}
            extra={more}
            onTakeOver={(tab) => {
              const u = new URL(location.href);
              u.searchParams.set("tab", tab);
              history.replaceState(history.state, "", u);
              go("browsers");
            }}
          />
        ) : view === "quick" ? (
          <>
            <header className="view-head">
              <h1 className="view-title">Quick jobs</h1>
              <span className="grow" />
              {filter}
              {more}
            </header>
            <div className="view-body view-list">
              <ListView
                tasks={shown.filter((t) => t.kind === "ephemeral")}
                loaded={!!tasks}
                filtered={!!q}
                onOpen={openTask}
                hidden={quickHidden}
              />
            </div>
          </>
        ) : view === "reader" ? (
          <ReaderView api={api} extra={more} />
        ) : view === "focus" ? (
          <FocusView extra={more} />
        ) : view === "notes" ? (
          <NotesView api={api} path={note} onOpen={setNote} live={live.notes} extra={more} />
        ) : view === "todos" ? (
          <TasksView api={api} live={live.todos} onOpenTask={openTask} onTasksChanged={refresh} extra={more} />
        ) : view === "home" ? (
          <TodayView
            api={api}
            live={live.todos}
            onOpenTask={openTask}
            onTasksChanged={refresh}
            onGo={go}
            onNewTask={() => setCreating({})}
            extra={more}
          />
        ) : view === "agents" ? (
          <AgentsView
            api={api}
            mode={mode}
            onMode={setMode}
            tasks={shown.filter((t) => t.kind === "durable")}
            loaded={!!tasks}
            failed={!!error}
            filtered={!!q}
            lines={live.lines}
            host={host}
            onHost={setHost}
            onOpen={openTask}
            onNew={(opts) => setCreating(opts ?? {})}
            onChanged={refresh}
            hidden={hiddenControls}
            usage={usage}
            names={names}
            main={agents?.find((a) => a.default)?.id}
            filter={filter}
            extra={more}
            chat={chat}
            onChat={setChat}
          />
        ) : (
          <BrowsersView api={api} logins={logins.data} loginsError={logins.error?.message ?? null} refreshLogins={logins.refresh} extra={more} />
        )}
      </main>
      <Toaster />
      <FocusClock title={title} />

      <nav className="tabbar" aria-label="Sections">
        <div className="tabbar-tabs">
          {[...TABBAR].map((v) => (
            <button
              key={v}
              className={view === v ? "on" : ""}
              onClick={() => go(v)}
              aria-current={view === v ? "page" : undefined}
              aria-label={TITLES[v]}
            >
              {ICONS[v](22, view === v)}
              {badges[v]?.n !== undefined && <span className={`tab-badge ${badges[v]?.warn ? "warn" : ""}`}>{badges[v]?.n}</span>}
            </button>
          ))}
          <Menu
            align="end"
            up
            button={(_o, toggle) => {
              const moreBadge = mobileMore.reduce((n, v) => n + (badges[v]?.n ?? 0), 0);
              const moreWarn = mobileMore.some((v) => badges[v]?.n && badges[v]?.warn);
              return (
                <button className={!TABBAR.includes(view) ? "on" : ""} onClick={toggle} aria-label="More">
                  {TABBAR.includes(view) ? <DotsThree size={22} weight="bold" /> : ICONS[view](22, true)}
                  {moreBadge > 0 && <span className={`tab-badge ${moreWarn ? "warn" : ""}`}>{moreBadge}</span>}
                </button>
              );
            }}
          >
            {(close) => (
              <>
                {mobileMore.map((v) => (
                  <MenuItem
                    key={v}
                    icon={ICONS[v](16)}
                    label={TITLES[v]}
                    hint={badges[v]?.n ? String(badges[v]?.n) : undefined}
                    checked={view === v}
                    onClick={() => (close(), go(v))}
                  />
                ))}
                <MenuItem icon={<GearSix size={16} />} label="Settings" onClick={() => (close(), setSettings(true))} />
              </>
            )}
          </Menu>
        </div>
        <button className="tabbar-compose" onClick={() => setCreating({})} aria-label="New task">
          <NotePencil size={22} />
        </button>
      </nav>

      {modal.value && (
        <NewTask
          leaving={modal.leaving}
          api={api}
          goal={modal.value.goal ?? ""}
          repo={modal.value.repo ?? ""}
          backlog={!!modal.value.backlog}
          onClose={() => setCreating(false)}
          onCreated={(t) => {
            setCreating(false);
            refresh();
            if (t.status !== "backlog") openTask(t.id);
          }}
        />
      )}
      {settings && <SettingsDialog api={api} onClose={() => setSettings(false)} onChanged={refreshAgents} />}
      {palette && (
        <Palette
          viewOk={viewOk}
          api={api}
          tasks={all}
          onClose={() => setPalette(false)}
          onGo={(v) => (go(v), setPalette(false))}
          onOpenTask={(id) => (openTask(id), setPalette(false))}
          onOpenNote={(p) => (openNote(p), setPalette(false))}
          onOpenProject={(r) => (openProject(r), setPalette(false))}
          onNewTask={(goal) => (setCreating({ goal }), setPalette(false))}
        />
      )}
    </div>
  );
}

