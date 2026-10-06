import { Cloud, Laptop, Lightning, Plus, SignOut, X } from "@phosphor-icons/react";
import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { client, type Api, type Status, type Task, type Usage } from "./api.ts";
import { initAuth, savedToken } from "./auth.ts";
import mark from "./logo-mark.svg";
import { TaskPanel } from "./TaskPanel.tsx";
import { ago, Button, Dot, IconButton, STATUS_WORD, usePoll } from "./ui.tsx";

type Auth = Awaited<ReturnType<typeof initAuth>>;

export default function App() {
  const [demo, setDemo] = useState<Api | null>(null);
  useEffect(() => {
    // Dev-only preview with sample data; the import is dropped from production builds.
    if (import.meta.env.DEV && new URLSearchParams(location.search).has("demo"))
      void import("./demo.ts").then((m) => setDemo(m.demoClient()));
  }, []);
  if (demo) return <Board api={demo} auth={null} onExpired={() => {}} />;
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
  return <Board api={api} auth={auth} onExpired={expired} />;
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
      <div className="signin-card rise">
        <img src={mark} alt="" className="mark-lg" />
        <h1>agents.</h1>
        <p>what neo and claude are working on. sign in with the google account neo knows; it only works from devices on your tailnet.</p>
        <div ref={el} className="gbutton" />
      </div>
    </main>
  );
}

const COLUMNS: { key: string; title: string; empty: string; match: (s: Status) => boolean }[] = [
  { key: "queued", title: "queued", empty: "nothing waiting to start.", match: (s) => s === "queued" },
  { key: "working", title: "working", empty: "nothing running.", match: (s) => s === "running" },
  { key: "blocker", title: "blocker", empty: "nothing needs you.", match: (s) => s === "blocked" },
  { key: "done", title: "done", empty: "nothing finished yet.", match: (s) => s === "done" || s === "failed" || s === "stopped" },
];

function Board({ api, auth, onExpired }: { api: Api; auth: Auth | null; onExpired: () => void }) {
  const { data: tasks, error, refresh } = usePoll(() => api.tasks(), 3000, "tasks");
  const { data: usage } = usePoll(() => api.usage(), 60_000, "usage");
  const [open, setOpen] = useState<number | null>(() => Number(new URLSearchParams(location.search).get("task")) || null);
  const [tray, setTray] = useState(false);
  const [creating, setCreating] = useState(false);

  useEffect(() => {
    if (error === "auth") onExpired();
  }, [error, onExpired]);
  useEffect(() => {
    const u = new URL(location.href);
    if (open) u.searchParams.set("task", String(open));
    else u.searchParams.delete("task");
    history.replaceState(null, "", u);
  }, [open]);
  useEffect(() => {
    const k = (e: KeyboardEvent) => {
      const typing = e.target instanceof HTMLElement && /^(TEXTAREA|INPUT|SELECT)$/.test(e.target.tagName);
      if (typing || e.metaKey || e.ctrlKey) return;
      if (e.key === "n") (e.preventDefault(), setCreating(true));
      if (e.key === "q") setTray((t) => !t);
      if (e.key === "Escape") setTray(false);
    };
    addEventListener("keydown", k);
    return () => removeEventListener("keydown", k);
  }, []);

  const durable = useMemo(() => (tasks ?? []).filter((t) => t.kind === "durable"), [tasks]);
  const quick = useMemo(() => (tasks ?? []).filter((t) => t.kind === "ephemeral"), [tasks]);
  const quickLive = quick.filter((t) => t.status === "running" || t.status === "queued").length;
  const quickBlocked = quick.filter((t) => t.status === "blocked").length;
  const blockers = durable.filter((t) => t.status === "blocked").length + quickBlocked;
  useEffect(() => {
    document.title = blockers ? `(${blockers}) agents` : "agents";
  }, [blockers]);
  const current = tasks?.find((t) => t.id === open) ?? null;

  return (
    <div className="app">
      <header className="top">
        <a className="brand" href="/" aria-label="agents">
          <img src={mark} alt="" className="mark" />
          <span>agents</span>
        </a>
        <UsageStrip usage={usage} />
        <div className="top-actions">
          <Button
            className={`quick-toggle ${tray ? "on" : ""} ${quickBlocked ? "alert" : ""}`}
            onClick={() => setTray(!tray)}
            title="quick jobs (q)"
          >
            <Lightning size={16} weight={quickLive ? "fill" : "regular"} />
            quick jobs
            {quickLive + quickBlocked > 0 && <span className="pill">{quickBlocked ? `${quickBlocked} need you` : quickLive}</span>}
          </Button>
          <Button variant="solid" onClick={() => setCreating(true)} title="new task (n)">
            <Plus size={16} weight="bold" />
            new task
          </Button>
          <IconButton
            label="sign out"
            onClick={() => {
              auth?.signOut();
              location.reload();
            }}
          >
            <SignOut size={18} />
          </IconButton>
        </div>
      </header>

      {error && error !== "auth" && <div className="banner">{error}</div>}

      <main className="kanban">
        {COLUMNS.map((c, ci) => {
          const items = durable.filter((t) => c.match(t.status)).slice(0, c.key === "done" ? 24 : 200);
          return (
            <section key={c.key} className={`column col-${c.key} rise`} style={{ animationDelay: `${ci * 0.08}s` }}>
              <h2 className="column-head">
                {c.title}
                <span className="count">{tasks ? items.length : ""}</span>
              </h2>
              <div className="cards">
                {!tasks && !error && <div className="card skeleton" />}
                {tasks && items.length === 0 && <p className="quiet">{c.empty}</p>}
                {items.map((t) => (
                  <Card key={t.id} t={t} active={t.id === open} onOpen={() => (setOpen(t.id), setTray(false))} />
                ))}
              </div>
            </section>
          );
        })}
      </main>

      {tray && (
        <>
          <div className="scrim light" onClick={() => setTray(false)} />
          <QuickTray tasks={quick} onOpen={(id) => (setOpen(id), setTray(false))} onClose={() => setTray(false)} />
        </>
      )}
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

function Card({ t, active, onOpen }: { t: Task; active: boolean; onOpen: () => void }) {
  const where = t.cwd?.replace(/^\/home\/ubuntu\/work\/?/, "").replace(/^~\/projects\/?/, "") || null;
  return (
    <button className={`card status-${t.status} ${active ? "active" : ""}`} onClick={onOpen}>
      <p className="card-goal">{t.goal}</p>
      {t.status === "blocked" && t.progress && <p className="card-ask">{t.progress.replace(/^waiting on Hanz: /, "")}</p>}
      {t.status === "running" && t.progress && <p className="card-progress">{t.progress}</p>}
      {t.status === "failed" && t.error && <p className="card-progress bad">{t.error}</p>}
      <div className="card-foot">
        <span className="card-id">#{t.id}</span>
        <span className="host" title={t.host === "mac" ? "on the mac" : "on ec2"}>
          {t.host === "mac" ? <Laptop size={13} /> : <Cloud size={13} />}
        </span>
        {where && <span className="card-where mono">{where}</span>}
        {(t.status === "failed" || t.status === "stopped") && <span className="tag">{t.status}</span>}
        {t.status === "done" && t.tmux && <span className="tag">open</span>}
        <span className="card-time">{ago(t.finished_at ?? t.started_at ?? t.created_at)}</span>
      </div>
    </button>
  );
}

function QuickTray({ tasks, onOpen, onClose }: { tasks: Task[]; onOpen: (id: number) => void; onClose: () => void }) {
  const live = tasks.filter((t) => t.status === "running" || t.status === "queued" || t.status === "blocked");
  const past = tasks.filter((t) => !live.includes(t)).slice(0, 30);
  const row = (t: Task) => (
    <li key={t.id}>
      <button className="quick-row" onClick={() => onOpen(t.id)}>
        <Dot status={t.status} />
        <span className="quick-goal">{t.goal}</span>
        <span className="quick-meta">
          {t.status === "blocked" ? "needs you" : t.status === "running" ? (t.progress ?? "working") : ago(t.finished_at ?? t.created_at)}
        </span>
      </button>
    </li>
  );
  return (
    <aside className="tray glass" aria-label="quick jobs">
      <header className="tray-head">
        <div>
          <h2>quick jobs</h2>
          <p>small lookups on the cheap model. they come and go.</p>
        </div>
        <IconButton label="close" onClick={onClose}>
          <X size={18} />
        </IconButton>
      </header>
      <div className="tray-body">
        <h3>now</h3>
        {live.length ? <ul className="quick-list">{live.map(row)}</ul> : <p className="quiet">nothing running.</p>}
        <h3>earlier</h3>
        {past.length ? <ul className="quick-list">{past.map(row)}</ul> : <p className="quiet">nothing yet.</p>}
      </div>
    </aside>
  );
}

function UsageStrip({ usage }: { usage: Usage | null }) {
  if (!usage || (!usage.claude && !usage.go)) return <div className="usage" />;
  const meter = (label: string, w?: { used_percentage: number; resets_at: number }) =>
    w && (
      <span
        className="meter"
        title={`resets ${new Date(w.resets_at * 1000).toLocaleString([], { weekday: "short", hour: "numeric", minute: "2-digit" })}`}
      >
        <span className="meter-label">{label}</span>
        <span className="meter-track">
          <span
            className={`meter-fill ${w.used_percentage >= 80 ? "hot" : ""}`}
            style={{ width: `${Math.min(100, w.used_percentage)}%` }}
          />
        </span>
        <span className="meter-num">{Math.round(w.used_percentage)}%</span>
      </span>
    );
  const go = usage.go?.models.reduce((a, m) => a + m.cost, 0) ?? 0;
  return (
    <div className="usage">
      {usage.claude && (
        <span className="usage-group" title={usage.claude.at ? `as of ${ago(usage.claude.at)}` : undefined}>
          <span className="usage-name">claude</span>
          {meter("5h", usage.claude.five_hour)}
          {meter("week", usage.claude.seven_day)}
        </span>
      )}
      {usage.go && (
        <span className="usage-group" title={usage.go.models.map((m) => `${m.model}: $${m.cost.toFixed(2)}`).join("\n") || undefined}>
          <span className="usage-name">go</span>
          <span className="meter-num">${go.toFixed(2)}</span>
          <span className="meter-label">this month</span>
        </span>
      )}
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
      <form className="modal glass rise-pop" onSubmit={submit}>
        <header className="modal-head">
          <h2>new task</h2>
          <IconButton label="close" onClick={onClose}>
            <X size={18} />
          </IconButton>
        </header>
        <textarea
          className="goal-input"
          autoFocus
          rows={4}
          value={goal}
          onChange={(e) => setGoal(e.target.value)}
          onKeyDown={(e) => e.key === "Enter" && !e.shiftKey && (e.preventDefault(), void submit())}
          placeholder="what should get done, and what does done look like?"
        />
        <div className="choice">
          <span className="choice-label">who</span>
          <div className="segmented">
            {(
              [
                ["auto", "let jev pick"],
                ["ephemeral", "quick job"],
                ["durable", "claude"],
              ] as const
            ).map(([k, l]) => (
              <button type="button" key={k} className={kind === k ? "on" : ""} onClick={() => setKind(k)}>
                {l}
              </button>
            ))}
          </div>
        </div>
        {kind !== "ephemeral" && (
          <>
            <div className="choice">
              <span className="choice-label">where</span>
              <div className="segmented">
                <button type="button" className={host === "ec2" ? "on" : ""} onClick={() => setHost("ec2")}>
                  <Cloud size={14} /> ec2
                </button>
                <button type="button" className={host === "mac" ? "on" : ""} onClick={() => setHost("mac")}>
                  <Laptop size={14} /> mac
                </button>
              </div>
            </div>
            <label className="choice">
              <span className="choice-label">folder</span>
              <input
                className="mono"
                value={cwd}
                onChange={(e) => setCwd(e.target.value)}
                placeholder={host === "mac" ? "~/projects/…" : "/home/ubuntu/work/…"}
              />
            </label>
          </>
        )}
        {err && <p className="bad">{err}</p>}
        <footer className="modal-foot">
          <span className="quiet">enter starts it · shift+enter for a new line</span>
          <Button variant="solid" type="submit" disabled={busy || !goal.trim()}>
            start
          </Button>
        </footer>
      </form>
    </>
  );
}
