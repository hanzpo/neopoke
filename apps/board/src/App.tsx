import {
  ChatsCircle,
  Cloud,
  Eye,
  EyeSlash,
  Kanban,
  Laptop,
  Lightning,
  List,
  MagnifyingGlass,
  Plus,
  SignOut,
  X,
} from "@phosphor-icons/react";
import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import { client, type Api, type Status, type Task, type Usage } from "./api.ts";
import { initAuth, savedToken } from "./auth.ts";
import mark from "./logo-mark.svg";
import { Chat } from "./Chat.tsx";
import { TaskPanel } from "./TaskPanel.tsx";
import { ago, Button, duration, IconButton, Lozenge, StatusIcon, usePoll } from "./ui.tsx";

type Auth = Awaited<ReturnType<typeof initAuth>>;
type View = "board" | "quick" | "chat";
const VIEWS: View[] = ["board", "quick", "chat"];
const TITLES: Record<View, string> = { board: "Board", quick: "Quick jobs", chat: "Chat with neo" };
type HostFilter = "all" | "ec2" | "mac";

export default function App() {
  const [demo, setDemo] = useState<Api | null>(null);
  useEffect(() => {
    // Dev-only preview with sample data; the import is dropped from production builds.
    if (import.meta.env.DEV && new URLSearchParams(location.search).has("demo"))
      void import("./demo.ts").then((m) => setDemo(m.demoClient()));
  }, []);
  if (demo) return <Shell api={demo} auth={null} onExpired={() => {}} />;
  return <Authed />;
}

function Authed() {
  const [token, setToken] = useState<string | null>(savedToken());
  const [auth, setAuth] = useState<Auth | null>(null);
  useEffect(() => {
    void initAuth(setToken).then(setAuth);
  }, []);
  const api = useMemo(() => (token ? client(token) : null), [token]);
  const expired = useCallback(() => {
    setToken(null);
    auth?.prompt();
  }, [auth]);
  if (!api) return <SignIn auth={auth} />;
  const pair = new URLSearchParams(location.search).get("pair");
  if (pair) return <Pair api={api} name={pair} />;
  return <Shell api={api} auth={auth} onExpired={expired} />;
}

/** Pairing a device (the iOS app opens this in a Safari sheet): mint a device token and
 *  hand it back through the app's own URL scheme, never anywhere else. */
function Pair({ api, name }: { api: Api; name: string }) {
  const [link, setLink] = useState<string | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const started = useRef(false);
  useEffect(() => {
    if (started.current) return;
    started.current = true;
    api.pairDevice(name).then(
      (d) => {
        const url = `agents://auth?token=${encodeURIComponent(d.token)}`;
        setLink(url);
        location.href = url;
      },
      (e: Error) => setErr(e.message),
    );
  }, [api, name]);
  return (
    <main className="signin">
      <div className="signin-card">
        <img src={mark} alt="" className="mark-lg" />
        <h1>{err ? "Couldn't pair" : "Pairing your device"}</h1>
        <p>{err ?? `Signing in “${name}” to agents. This page hands it back to the app.`}</p>
        {link && (
          <a className="btn btn-primary" href={link}>
            Open the app
          </a>
        )}
      </div>
    </main>
  );
}

function SignIn({ auth }: { auth: Auth | null }) {
  const el = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (auth && el.current) {
      auth.button(el.current);
      auth.prompt();
    }
  }, [auth]);
  return (
    <main className="signin">
      <div className="signin-card">
        <img src={mark} alt="" className="mark-lg" />
        <h1>Sign in to agents</h1>
        <p>
          Everything neo and Claude are working on. Use the Google account neo knows; the board only works from devices on your tailnet.
        </p>
        <div ref={el} className="gbutton" />
      </div>
    </main>
  );
}

const COLUMNS: { key: Status; title: string; empty: string; match: (s: Status) => boolean }[] = [
  { key: "queued", title: "Queued", empty: "Nothing waiting to start.", match: (s) => s === "queued" },
  { key: "running", title: "Working", empty: "Nothing running.", match: (s) => s === "running" },
  { key: "blocked", title: "Needs you", empty: "Nothing is waiting on you.", match: (s) => s === "blocked" },
  { key: "awaiting", title: "Awaiting instructions", empty: "Nothing finished its turn.", match: (s) => s === "awaiting" },
  { key: "done", title: "Done", empty: "Nothing finished yet.", match: (s) => s === "done" || s === "failed" || s === "stopped" },
];

function Shell({ api, auth, onExpired }: { api: Api; auth: Auth | null; onExpired: () => void }) {
  const { data: tasks, error, refresh } = usePoll(() => api.tasks(), 3000, "tasks");
  const { data: usage } = usePoll(() => api.usage(), 60_000, "usage");
  const params = new URLSearchParams(location.search);
  const [view, setView] = useState<View>(VIEWS.find((v) => v === params.get("view")) ?? "board");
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
    if (error === "auth") onExpired();
  }, [error, onExpired]);
  useEffect(() => {
    const u = new URL(location.href);
    if (open) u.searchParams.set("task", String(open));
    else u.searchParams.delete("task");
    if (view !== "board") u.searchParams.set("view", view);
    else u.searchParams.delete("view");
    history.replaceState(null, "", u);
  }, [open, view]);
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
    (!q || `${t.id} ${t.goal} ${t.cwd ?? ""}`.toLowerCase().includes(q)) && (host === "all" || t.kind === "ephemeral" || t.host === host);
  const all = tasks ?? [];
  const visible = (t: Task) => showHidden || !t.hidden;
  const durable = all.filter((t) => t.kind === "durable" && matches(t) && visible(t));
  const quick = all.filter((t) => t.kind === "ephemeral" && matches(t) && visible(t));
  const hiddenCount = (kind: Task["kind"]) => all.filter((t) => t.kind === kind && t.hidden).length;
  const finished = (s: Status) => s === "done" || s === "failed" || s === "stopped";
  const hideAll = async (kind: Task["kind"]) => {
    await api.hideFinished(kind).catch(() => {});
    refresh();
  };
  const count = (pred: (t: Task) => boolean) => all.filter(pred).length;
  const dayAgo = Date.now() - 86_400_000;
  const stats = {
    blocked: count((t) => t.status === "blocked"),
    running: count((t) => t.status === "running"),
    awaiting: count((t) => t.status === "awaiting"),
    doneToday: count((t) => t.status === "done" && !!t.finished_at && Date.parse(t.finished_at) > dayAgo),
  };
  const quickLive = count((t) => t.kind === "ephemeral" && (t.status === "running" || t.status === "queued" || t.status === "blocked"));
  useEffect(() => {
    document.title = stats.blocked ? `(${stats.blocked}) Agents` : "Agents";
  }, [stats.blocked]);
  const current = all.find((t) => t.id === open) ?? null;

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
        <nav className="nav">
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
            badge={quickLive || undefined}
          />
          <NavItem icon={<ChatsCircle size={18} />} label="Chat with neo" active={view === "chat"} onClick={() => setView("chat")} />
        </nav>
        <div className="sidebar-foot">
          <UsageCard usage={usage} />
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
          {view !== "chat" && (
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
            <div className="segmented host-filter" role="group" aria-label="Host">
              {(["all", "ec2", "mac"] as const).map((h) => (
                <button key={h} className={host === h ? "on" : ""} onClick={() => setHost(h)}>
                  {h === "all" ? "All hosts" : h === "ec2" ? "EC2" : "Mac"}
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

        {error && error !== "auth" && <div className="banner">{error}</div>}

        <div className="content">
          {view === "board" ? (
            <>
              <section className="stats">
                <Stat label="Needs you" value={stats.blocked} tone={stats.blocked ? "warn" : undefined} hint="Asked you something" />
                <Stat label="Working" value={stats.running} hint="Claude and quick jobs" />
                <Stat label="Awaiting instructions" value={stats.awaiting} hint="Finished a turn, window open" />
                <Stat label="Done today" value={stats.doneToday} hint="Last 24 hours" />
              </section>
              <section className="kanban">
                {COLUMNS.map((c) => {
                  const items = durable.filter((t) => c.match(t.status)).slice(0, c.key === "done" ? 30 : 200);
                  return (
                    <div key={c.key} className={`column col-${c.key}`}>
                      <div className="column-head">
                        <StatusIcon status={c.key} />
                        <span className="column-title">{c.title}</span>
                        <span className="count">{tasks ? items.length : "–"}</span>
                        {c.key === "done" && tasks && (
                          <span className="column-actions">
                            {hiddenCount("durable") > 0 && (
                              <IconButton
                                label={showHidden ? "Don't show hidden tasks" : `Show ${hiddenCount("durable")} hidden`}
                                className="small"
                                onClick={() => setShowHidden(!showHidden)}
                              >
                                {showHidden ? <EyeSlash size={15} /> : <Eye size={15} />}
                              </IconButton>
                            )}
                            {items.some((t) => finished(t.status) && !t.hidden) && (
                              <IconButton label="Hide all finished" className="small" onClick={() => void hideAll("durable")}>
                                <EyeSlash size={15} />
                              </IconButton>
                            )}
                          </span>
                        )}
                      </div>
                      <div className="cards">
                        {!tasks && !error && <div className="card skeleton" />}
                        {tasks && items.length === 0 && <p className="column-empty">{q ? "No matches." : c.empty}</p>}
                        {items.map((t) => (
                          <Card key={t.id} t={t} active={t.id === open} onOpen={() => setOpen(t.id)} />
                        ))}
                      </div>
                    </div>
                  );
                })}
              </section>
              <details className="mobile-only usage-details">
                <summary>Usage</summary>
                <UsageCard usage={usage} />
              </details>
            </>
          ) : view === "quick" ? (
            <>
              <div className="view-actions">
                {hiddenCount("ephemeral") > 0 && (
                  <Button variant="subtle" onClick={() => setShowHidden(!showHidden)}>
                    {showHidden ? <EyeSlash size={16} /> : <Eye size={16} />}
                    {showHidden ? "Don't show hidden" : `Show ${hiddenCount("ephemeral")} hidden`}
                  </Button>
                )}
                {quick.some((t) => finished(t.status) && !t.hidden) && (
                  <Button onClick={() => void hideAll("ephemeral")}>
                    <EyeSlash size={16} />
                    Hide finished
                  </Button>
                )}
              </div>
              <QuickTable tasks={quick} loaded={!!tasks} filtered={!!q} onOpen={setOpen} active={open} />
            </>
          ) : (
            <Chat api={api} />
          )}
        </div>
      </div>

      <nav className="tabbar" aria-label="Sections">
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
          {quickLive > 0 && <span className="tab-badge">{quickLive}</span>}
        </button>
        <button className={view === "chat" ? "on" : ""} onClick={() => setView("chat")} aria-current={view === "chat" ? "page" : undefined}>
          <ChatsCircle size={22} weight={view === "chat" ? "fill" : "regular"} />
          Chat
        </button>
      </nav>

      {current && (
        <>
          <div className="scrim" onClick={() => setOpen(null)} />
          <TaskPanel api={api} task={current} onClose={() => setOpen(null)} onChanged={refresh} />
        </>
      )}
      {creating && (
        <NewTask
          api={api}
          onClose={() => setCreating(false)}
          onCreated={(t) => {
            setCreating(false);
            refresh();
            setOpen(t.id);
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

function Stat({ label, value, hint, tone }: { label: string; value: number; hint: string; tone?: "warn" }) {
  return (
    <div className={`stat ${tone ?? ""}`}>
      <div className="stat-label">{label}</div>
      <div className="stat-value">{value}</div>
      <div className="stat-hint">{hint}</div>
    </div>
  );
}

function Card({ t, active, onOpen }: { t: Task; active: boolean; onOpen: () => void }) {
  const where = t.cwd?.replace(/^\/home\/ubuntu\/projects\/?/, "").replace(/^~\/projects\/?/, "") || null;
  return (
    <button className={`card ${active ? "active" : ""} card-${t.status} ${t.hidden ? "is-hidden" : ""}`} onClick={onOpen}>
      <div className="card-top">
        <StatusIcon status={t.status} />
        <span className="card-key">#{t.id}</span>
        {(t.status === "failed" || t.status === "stopped") && (
          <span className={`chip ${t.status === "failed" ? "chip-bad" : ""}`}>{t.status === "failed" ? "Failed" : "Stopped"}</span>
        )}
        {t.status === "done" && t.tmux && <span className="chip">Window open</span>}
        <span className="card-time">{ago(t.finished_at ?? t.started_at ?? t.created_at)}</span>
      </div>
      <p className="card-title">{t.goal}</p>
      {t.status === "blocked" && t.progress && (
        <div className="card-ask">
          <span>{t.progress.replace(/^waiting on Hanz: /, "")}</span>
        </div>
      )}
      {t.status === "running" && t.progress && <p className="card-sub">{t.progress}</p>}
      {t.status === "awaiting" && t.result && <p className="card-sub">{t.result}</p>}
      {t.status === "failed" && t.error && <p className="card-sub bad">{t.error}</p>}
      <div className="card-meta">
        <span className="chip">
          {t.host === "mac" ? <Laptop size={13} /> : <Cloud size={13} />}
          {t.host === "mac" ? "Mac" : "EC2"}
        </span>
        {where && <span className="chip mono">{where}</span>}
      </div>
    </button>
  );
}

function QuickTable(p: { tasks: Task[]; loaded: boolean; filtered: boolean; onOpen: (id: number) => void; active: number | null }) {
  if (!p.loaded) return <div className="table-wrap skeleton" style={{ height: 240 }} />;
  if (!p.tasks.length)
    return (
      <div className="empty-state">
        <List size={28} />
        <p>{p.filtered ? "No quick jobs match." : "No quick jobs yet. neo starts these for small lookups."}</p>
      </div>
    );
  return (
    <div className="table-wrap">
      <table className="table">
        <thead>
          <tr>
            <th style={{ width: 130 }}>Status</th>
            <th>Job</th>
            <th className="hide-sm">Latest</th>
            <th style={{ width: 110 }} className="hide-sm">
              Started
            </th>
            <th style={{ width: 80 }} className="num hide-sm">
              Took
            </th>
          </tr>
        </thead>
        <tbody>
          {p.tasks.map((t) => (
            <tr
              key={t.id}
              className={t.id === p.active ? "active" : ""}
              onClick={() => p.onOpen(t.id)}
              tabIndex={0}
              onKeyDown={(e) => e.key === "Enter" && p.onOpen(t.id)}
            >
              <td>
                <Lozenge status={t.status} />
              </td>
              <td className="cell-title">
                <span className="cell-key">#{t.id}</span> {t.goal}
              </td>
              <td className="cell-muted hide-sm">
                <span className="clamp">{t.status === "running" ? (t.progress ?? "") : (t.result ?? t.error ?? "")}</span>
              </td>
              <td className="cell-muted hide-sm">{ago(t.started_at ?? t.created_at)}</td>
              <td className="num cell-muted hide-sm">{duration(t.started_at, t.finished_at)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function UsageCard({ usage }: { usage: Usage | null }) {
  const fmt = (ms: number) => new Date(ms).toLocaleString([], { weekday: "short", hour: "numeric", minute: "2-digit" });
  const meter = (label: string, pct?: number, resetsMs?: number) =>
    pct !== undefined && (
      <div className="meter" title={resetsMs ? `Resets ${fmt(resetsMs)}` : undefined}>
        <div className="meter-row">
          <span>{label}</span>
          <span className="meter-num">{Math.round(pct)}%</span>
        </div>
        <div className="meter-track">
          <div className={`meter-fill ${pct >= 80 ? "hot" : ""}`} style={{ width: `${Math.min(100, pct)}%` }} />
        </div>
      </div>
    );
  const c = usage?.claude;
  const g = usage?.go;
  return (
    <div className="usage-card">
      <div className="usage-title">Usage</div>
      {c ? (
        <>
          {meter("Claude · 5 hours", c.five_hour?.used_percentage, c.five_hour && c.five_hour.resets_at * 1000)}
          {meter("Claude · week", c.seven_day?.used_percentage, c.seven_day && c.seven_day.resets_at * 1000)}
        </>
      ) : (
        <div className="usage-none">Claude usage shows up once a session reports it.</div>
      )}
      {g && (
        <>
          {meter("OpenCode Go · 5 hours", g.rolling?.percent, g.rolling && Date.parse(g.rolling.resetsAt))}
          {meter("OpenCode Go · week", g.weekly?.percent, g.weekly && Date.parse(g.weekly.resetsAt))}
          {meter("OpenCode Go · month", g.monthly?.percent, g.monthly && Date.parse(g.monthly.resetsAt))}
        </>
      )}
      {c?.at && <div className="usage-none">Claude as of {ago(c.at).toLowerCase()}</div>}
    </div>
  );
}

function NewTask({ api, onClose, onCreated }: { api: Api; onClose: () => void; onCreated: (t: Task) => void }) {
  const [goal, setGoal] = useState("");
  const [kind, setKind] = useState<"auto" | "ephemeral" | "durable">("auto");
  const [host, setHost] = useState<"ec2" | "mac">("ec2");
  const [cwd, setCwd] = useState("");
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const submit = async (e?: FormEvent) => {
    e?.preventDefault();
    if (!goal.trim() || busy) return;
    setBusy(true);
    try {
      onCreated(await api.create({ goal: goal.trim(), kind: kind === "auto" ? undefined : kind, host, cwd: cwd.trim() || undefined }));
    } catch (e2) {
      setErr((e2 as Error).message);
      setBusy(false);
    }
  };
  useEffect(() => {
    const k = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    addEventListener("keydown", k);
    return () => removeEventListener("keydown", k);
  }, [onClose]);
  return (
    <>
      <div className="scrim" onClick={onClose} />
      <form className="modal" onSubmit={submit} role="dialog" aria-label="New task">
        <header className="modal-head">
          <h2>New task</h2>
          <IconButton label="Close" onClick={onClose}>
            <X size={18} />
          </IconButton>
        </header>
        <div className="modal-body">
          <label className="form-field">
            <span className="form-label">What should get done?</span>
            <textarea
              autoFocus
              rows={4}
              value={goal}
              onChange={(e) => setGoal(e.target.value)}
              onKeyDown={(e) => e.key === "Enter" && !e.shiftKey && (e.preventDefault(), void submit())}
              placeholder="Describe the outcome and what done looks like."
            />
          </label>
          <div className="form-field">
            <span className="form-label">Run as</span>
            <div className="options">
              {(
                [
                  ["auto", "Let Jev decide", "Picks from the goal"],
                  ["ephemeral", "Quick job", "Cheap model, minutes"],
                  ["durable", "Claude", "Claude Code in tmux"],
                ] as const
              ).map(([k, l, d]) => (
                <button type="button" key={k} className={`option ${kind === k ? "on" : ""}`} onClick={() => setKind(k)}>
                  <span className="option-title">{l}</span>
                  <span className="option-desc">{d}</span>
                </button>
              ))}
            </div>
          </div>
          {kind !== "ephemeral" && (
            <div className="form-row">
              <div className="form-field">
                <span className="form-label">Host</span>
                <div className="segmented">
                  <button type="button" className={host === "ec2" ? "on" : ""} onClick={() => setHost("ec2")}>
                    <Cloud size={14} /> EC2
                  </button>
                  <button type="button" className={host === "mac" ? "on" : ""} onClick={() => setHost("mac")}>
                    <Laptop size={14} /> Mac
                  </button>
                </div>
              </div>
              <label className="form-field grow">
                <span className="form-label">Folder (optional)</span>
                <input
                  className="mono"
                  value={cwd}
                  onChange={(e) => setCwd(e.target.value)}
                  placeholder={host === "mac" ? "~/projects/…" : "/home/ubuntu/projects/…"}
                />
              </label>
            </div>
          )}
          {err && <p className="form-error">{err}</p>}
        </div>
        <footer className="modal-foot">
          <span className="hint">
            <kbd>Enter</kbd> to start · <kbd>Shift</kbd>+<kbd>Enter</kbd> for a new line
          </span>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" type="submit" disabled={busy || !goal.trim()}>
            Start task
          </Button>
        </footer>
      </form>
    </>
  );
}
