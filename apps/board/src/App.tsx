import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import { AuthError, client, type Api, type Status, type Task, type TaskEvent, type TranscriptEntry, type Usage } from "./api.ts";
import { initAuth, savedToken } from "./auth.ts";

type Auth = Awaited<ReturnType<typeof initAuth>>;

const COLUMNS: { key: string; title: string; match: (s: Status) => boolean }[] = [
  { key: "queued", title: "Queued", match: (s) => s === "queued" },
  { key: "working", title: "Working", match: (s) => s === "running" },
  { key: "blocker", title: "Blocker", match: (s) => s === "blocked" },
  { key: "done", title: "Done", match: (s) => s === "done" || s === "failed" || s === "stopped" },
];

function ago(iso: string | null): string {
  if (!iso) return "";
  const s = Math.max(0, (Date.now() - Date.parse(iso)) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}

function usePoll<T>(fn: (() => Promise<T>) | null, ms: number, deps: unknown[]): [T | null, string | null, () => void] {
  const [data, setData] = useState<T | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const fnRef = useRef(fn);
  fnRef.current = fn;
  const run = useCallback(() => {
    const f = fnRef.current;
    if (!f) return;
    f().then(
      (d) => {
        setData(d);
        setErr(null);
      },
      (e: Error) => setErr(e instanceof AuthError ? "auth" : e.message),
    );
  }, []);
  useEffect(() => {
    setData(null);
    run();
    const t = setInterval(run, ms);
    return () => clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);
  return [data, err, run];
}

export default function App() {
  const [token, setToken] = useState<string | null>(savedToken());
  const [auth, setAuth] = useState<Auth | null>(null);
  useEffect(() => {
    void initAuth(setToken).then(setAuth);
  }, []);
  if (!token) return <SignIn auth={auth} />;
  return <Board api={client(token)} token={token} auth={auth} onExpired={() => (setToken(null), auth?.prompt())} />;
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
        <div className="brand-mark" aria-hidden />
        <h1>neo agents</h1>
        <p>Sign in with the Google account neo knows. The board only works from devices on your tailnet.</p>
        <div ref={el} className="gbutton" />
      </div>
    </main>
  );
}

function Board({ api, token, auth, onExpired }: { api: Api; token: string; auth: Auth | null; onExpired: () => void }) {
  const [tasks, err, refresh] = usePoll(() => api.tasks(), 4000, [token]);
  const [usage] = usePoll(() => api.usage(), 60_000, [token]);
  const [open, setOpen] = useState<number | null>(() => Number(new URLSearchParams(location.search).get("task")) || null);
  const [creating, setCreating] = useState(false);

  useEffect(() => {
    if (err === "auth") onExpired();
  }, [err, onExpired]);
  useEffect(() => {
    const u = new URL(location.href);
    if (open) u.searchParams.set("task", String(open));
    else u.searchParams.delete("task");
    history.replaceState(null, "", u);
  }, [open]);

  const durable = useMemo(() => (tasks ?? []).filter((t) => t.kind === "durable"), [tasks]);
  const ephemeral = useMemo(() => (tasks ?? []).filter((t) => t.kind === "ephemeral").slice(0, 24), [tasks]);
  const blockers = durable.filter((t) => t.status === "blocked").length + ephemeral.filter((t) => t.status === "blocked").length;
  useEffect(() => {
    document.title = blockers ? `(${blockers}) neo agents` : "neo agents";
  }, [blockers]);
  const current = tasks?.find((t) => t.id === open) ?? null;

  return (
    <div className="app">
      <header className="top">
        <div className="brand">
          <div className="brand-mark" aria-hidden />
          <span>neo agents</span>
        </div>
        <UsagePanel usage={usage} />
        <div className="top-actions">
          <button className="btn primary" onClick={() => setCreating(true)}>
            New task
          </button>
          <button
            className="btn ghost"
            onClick={() => {
              auth?.signOut();
              location.reload();
            }}
          >
            Sign out
          </button>
        </div>
      </header>

      {err && err !== "auth" && <div className="banner">{err}</div>}
      {!tasks && !err && <div className="loading">Loading tasks…</div>}

      {tasks && (
        <>
          <section className="ephemeral">
            <div className="section-head">
              <h2>Ephemeral</h2>
              <span className="muted">quick jobs on the cheap model</span>
            </div>
            {ephemeral.length === 0 ? (
              <p className="muted empty">No ephemeral tasks yet.</p>
            ) : (
              <div className="chips">
                {ephemeral.map((t) => (
                  <button key={t.id} className={`chip ${t.status}`} onClick={() => setOpen(t.id)} title={t.goal}>
                    <span className={`dot ${t.status}`} />
                    <span className="chip-id">#{t.id}</span>
                    <span className="chip-goal">{t.goal}</span>
                    <span className="chip-time">{ago(t.finished_at ?? t.started_at ?? t.created_at)}</span>
                  </button>
                ))}
              </div>
            )}
          </section>

          <section className="kanban">
            {COLUMNS.map((c) => {
              const items = durable.filter((t) => c.match(t.status)).slice(0, c.key === "done" ? 20 : 100);
              return (
                <div key={c.key} className={`column col-${c.key}`}>
                  <div className="column-head">
                    <h2>{c.title}</h2>
                    <span className="count">{items.length}</span>
                  </div>
                  <div className="cards">
                    {items.map((t) => (
                      <Card key={t.id} t={t} onOpen={() => setOpen(t.id)} />
                    ))}
                    {items.length === 0 && <p className="muted empty">Nothing here.</p>}
                  </div>
                </div>
              );
            })}
          </section>
        </>
      )}

      {current && <Drawer api={api} task={current} onClose={() => setOpen(null)} onChange={refresh} />}
      {creating && (
        <NewTask
          api={api}
          onClose={() => setCreating(false)}
          onCreated={(t) => {
            setCreating(false);
            refresh();
            if (t.kind === "durable") setOpen(t.id);
          }}
        />
      )}
    </div>
  );
}

function Card({ t, onOpen }: { t: Task; onOpen: () => void }) {
  return (
    <button className={`card status-${t.status}`} onClick={onOpen}>
      <div className="card-top">
        <span className="card-id">#{t.id}</span>
        <span className={`host host-${t.host}`}>{t.host === "mac" ? "Mac" : "EC2"}</span>
        {t.status === "failed" && <span className="badge bad">failed</span>}
        {t.status === "stopped" && <span className="badge">stopped</span>}
        {t.status === "done" && t.tmux && <span className="badge">window open</span>}
      </div>
      <p className="card-goal">{t.goal}</p>
      {t.progress && <p className="card-progress">{t.progress}</p>}
      <div className="card-foot">
        {t.cwd && <span className="mono">{t.cwd.replace(/^\/home\/ubuntu\/work\/?/, "~work/")}</span>}
        <span>{ago(t.finished_at ?? t.started_at ?? t.created_at)}</span>
      </div>
    </button>
  );
}

function UsagePanel({ usage }: { usage: Usage | null }) {
  if (!usage || (!usage.claude && !usage.go)) return <div className="usage" />;
  const bar = (label: string, w?: { used_percentage: number; resets_at: number }) =>
    w ? (
      <div className="meter" title={`resets ${new Date(w.resets_at * 1000).toLocaleString()}`}>
        <span className="meter-label">{label}</span>
        <span className="meter-track">
          <span
            className={`meter-fill ${w.used_percentage >= 80 ? "hot" : ""}`}
            style={{ width: `${Math.min(100, w.used_percentage)}%` }}
          />
        </span>
        <span className="meter-num">{Math.round(w.used_percentage)}%</span>
      </div>
    ) : null;
  const goTotal = usage.go?.models.reduce((a, m) => a + m.cost, 0) ?? 0;
  return (
    <div className="usage">
      {usage.claude && (
        <div className="usage-group" title={usage.claude.at ? `as of ${new Date(usage.claude.at).toLocaleString()}` : undefined}>
          <span className="usage-name">Claude</span>
          {bar("5h", usage.claude.five_hour)}
          {bar("week", usage.claude.seven_day)}
        </div>
      )}
      {usage.go && (
        <div className="usage-group" title={usage.go.models.map((m) => `${m.model}: $${m.cost.toFixed(2)}`).join("\n")}>
          <span className="usage-name">Go</span>
          <span className="usage-go">${goTotal.toFixed(2)} this month</span>
        </div>
      )}
    </div>
  );
}

function Drawer({ api, task, onClose, onChange }: { api: Api; task: Task; onClose: () => void; onChange: () => void }) {
  const durable = task.kind === "durable";
  const [tab, setTab] = useState<"transcript" | "screen" | "events">(durable ? "transcript" : "events");
  const [note, setNote] = useState<string | null>(null);
  useEffect(() => setTab(durable ? "transcript" : "events"), [task.id, durable]);
  useEffect(() => {
    const k = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    addEventListener("keydown", k);
    return () => removeEventListener("keydown", k);
  }, [onClose]);

  const act = async (p: Promise<{ message: string }>) => {
    try {
      setNote((await p).message);
      onChange();
    } catch (e) {
      setNote((e as Error).message);
    }
  };
  const live = task.status === "running" || task.status === "blocked" || task.status === "queued";

  return (
    <>
      <div className="scrim" onClick={onClose} />
      <aside className="drawer" aria-label={`Task ${task.id}`}>
        <div className="drawer-head">
          <div>
            <div className="drawer-meta">
              <span className={`dot ${task.status}`} />
              <span>
                #{task.id} · {durable ? `durable on ${task.host === "mac" ? "Mac" : "EC2"}` : "ephemeral"} · {task.status}
              </span>
            </div>
            <h3>{task.goal}</h3>
            {task.cwd && <div className="mono muted">{task.cwd}</div>}
          </div>
          <button className="btn ghost icon" onClick={onClose} aria-label="Close">
            ✕
          </button>
        </div>

        <div className="drawer-actions">
          {task.attach && (
            <button
              className="btn"
              onClick={() => void navigator.clipboard.writeText(task.attach!).then(() => setNote("Attach command copied"))}
            >
              Copy attach command
            </button>
          )}
          {live && (
            <button className="btn" onClick={() => void act(api.stop(task.id))}>
              {durable ? "Interrupt" : "Stop"}
            </button>
          )}
          {durable && task.tmux && (
            <button
              className="btn danger"
              onClick={() => confirm(`Close task #${task.id} and kill its window?`) && void act(api.close(task.id))}
            >
              Mark done & close window
            </button>
          )}
        </div>
        {note && <div className="note">{note}</div>}
        {task.status === "blocked" && (
          <div className="blocker-note">{task.progress?.replace(/^waiting on Hanz: /, "") ?? "Waiting on you"}</div>
        )}

        <div className="tabs" role="tablist">
          {(durable ? (["transcript", "screen", "events"] as const) : (["events"] as const)).map((t) => (
            <button key={t} role="tab" aria-selected={tab === t} className={tab === t ? "tab on" : "tab"} onClick={() => setTab(t)}>
              {t[0]!.toUpperCase() + t.slice(1)}
            </button>
          ))}
        </div>
        <div className="drawer-body">
          {tab === "transcript" && <Transcript api={api} id={task.id} />}
          {tab === "screen" && <Screen api={api} id={task.id} />}
          {tab === "events" && <Events api={api} task={task} />}
        </div>

        <div className="composer">
          <Composer
            label={durable ? (task.status === "blocked" ? "Answer Claude" : "Message Claude") : "Message the worker"}
            placeholder={durable ? "Typed straight into Claude's prompt" : "Steers the running worker"}
            onSend={(text) => act(api.message(task.id, text))}
            multiline
          />
          {durable && task.tmux && (
            <div className="composer-row">
              <Composer label="Shell" placeholder="Runs in the task's shell pane" mono onSend={(c) => act(api.shell(task.id, c))} />
              <Composer
                label="Dev server"
                placeholder="npm run dev (empty stops it)"
                mono
                allowEmpty
                onSend={(c) => act(api.dev(task.id, c || null))}
              />
            </div>
          )}
        </div>
      </aside>
    </>
  );
}

function Composer(props: {
  label: string;
  placeholder: string;
  onSend: (text: string) => Promise<void>;
  multiline?: boolean;
  mono?: boolean;
  allowEmpty?: boolean;
}) {
  const [v, setV] = useState("");
  const [busy, setBusy] = useState(false);
  const submit = async (e?: FormEvent) => {
    e?.preventDefault();
    if ((!v.trim() && !props.allowEmpty) || busy) return;
    setBusy(true);
    await props.onSend(v.trim());
    setBusy(false);
    setV("");
  };
  return (
    <form className="field" onSubmit={submit}>
      <label>{props.label}</label>
      <div className="field-row">
        {props.multiline ? (
          <textarea
            value={v}
            rows={2}
            placeholder={props.placeholder}
            onChange={(e) => setV(e.target.value)}
            onKeyDown={(e) => e.key === "Enter" && (e.metaKey || e.ctrlKey) && void submit()}
          />
        ) : (
          <input className={props.mono ? "mono" : ""} value={v} placeholder={props.placeholder} onChange={(e) => setV(e.target.value)} />
        )}
        <button className="btn" disabled={busy}>
          Send
        </button>
      </div>
    </form>
  );
}

function Scroller({ children, dep }: { children: ReactNode; dep: unknown }) {
  const el = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  useEffect(() => {
    if (stick.current && el.current) el.current.scrollTop = el.current.scrollHeight;
  }, [dep]);
  return (
    <div
      className="scroller"
      ref={el}
      onScroll={(e) => {
        const t = e.currentTarget;
        stick.current = t.scrollHeight - t.scrollTop - t.clientHeight < 40;
      }}
    >
      {children}
    </div>
  );
}

function Transcript({ api, id }: { api: Api; id: number }) {
  const [entries, err] = usePoll(() => api.transcript(id), 3000, [id]);
  if (err) return <p className="muted">{err}</p>;
  if (!entries) return <p className="muted">Loading transcript…</p>;
  if (!entries.length) return <p className="muted">No transcript yet. It appears once Claude has started.</p>;
  return (
    <Scroller dep={entries.length}>
      {entries.map((e: TranscriptEntry, i: number) => (
        <TranscriptRow key={i} e={e} />
      ))}
    </Scroller>
  );
}

function TranscriptRow({ e }: { e: TranscriptEntry }) {
  const [openRow, setOpenRow] = useState(false);
  if (e.kind === "text")
    return (
      <div className={`msg ${e.role}`}>
        <div className="msg-who">{e.role === "user" ? "You / neo" : "Claude"}</div>
        <div className="msg-text">{e.text}</div>
      </div>
    );
  const label = e.kind === "tool" ? e.text.split(" ")[0] : e.kind === "result" ? "result" : "thinking";
  return (
    <button className={`step ${e.kind}`} onClick={() => setOpenRow(!openRow)}>
      <span className="step-kind">{label}</span>
      <span className={openRow ? "step-text full" : "step-text"}>{e.kind === "tool" ? e.text.slice(label!.length + 1) : e.text}</span>
    </button>
  );
}

function Screen({ api, id }: { api: Api; id: number }) {
  const [pane, setPane] = useState(0);
  const [s, err] = usePoll(() => api.screen(id, pane), 2000, [id, pane]);
  return (
    <div className="screen-wrap">
      <div className="pane-tabs">
        {["Claude", "Shell", "Dev"].map((n, i) => (
          <button key={n} className={pane === i ? "tab on" : "tab"} onClick={() => setPane(i)}>
            {n}
          </button>
        ))}
      </div>
      <Scroller dep={s?.screen}>
        <pre className="screen">{err ?? s?.screen ?? "…"}</pre>
      </Scroller>
    </div>
  );
}

function Events({ api, task }: { api: Api; task: Task }) {
  const [d] = usePoll(() => api.task(task.id), 3000, [task.id]);
  const events: TaskEvent[] = d?.events ?? [];
  return (
    <Scroller dep={events.length}>
      {task.context && (
        <div className="msg user">
          <div className="msg-who">Context</div>
          <div className="msg-text">{task.context}</div>
        </div>
      )}
      {events.map((e) => (
        <div key={e.id} className="event">
          <span className="event-ts">{new Date(e.ts).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}</span>
          <span className="event-kind">{e.kind}</span>
          <span className="event-text">{e.text}</span>
        </div>
      ))}
      {(task.result || task.error) && (
        <div className={`msg assistant ${task.error ? "error" : ""}`}>
          <div className="msg-who">{task.error ? "Error" : "Result"}</div>
          <div className="msg-text">{task.result ?? task.error}</div>
        </div>
      )}
    </Scroller>
  );
}

function NewTask({ api, onClose, onCreated }: { api: Api; onClose: () => void; onCreated: (t: Task) => void }) {
  const [goal, setGoal] = useState("");
  const [kind, setKind] = useState("auto");
  const [host, setHost] = useState("ec2");
  const [cwd, setCwd] = useState("");
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!goal.trim()) return;
    setBusy(true);
    try {
      onCreated(await api.create({ goal: goal.trim(), kind: kind === "auto" ? undefined : kind, host, cwd: cwd.trim() || undefined }));
    } catch (e2) {
      setErr((e2 as Error).message);
      setBusy(false);
    }
  };
  return (
    <>
      <div className="scrim" onClick={onClose} />
      <form className="modal" onSubmit={submit}>
        <h3>New task</h3>
        <div className="field">
          <label>Goal</label>
          <textarea
            autoFocus
            rows={4}
            value={goal}
            onChange={(e) => setGoal(e.target.value)}
            placeholder="What should get done, and what does done look like?"
          />
        </div>
        <div className="modal-row">
          <div className="field">
            <label>Kind</label>
            <select value={kind} onChange={(e) => setKind(e.target.value)}>
              <option value="auto">Let Jev decide</option>
              <option value="ephemeral">Ephemeral (cheap, quick)</option>
              <option value="durable">Durable (Claude in tmux)</option>
            </select>
          </div>
          <div className="field">
            <label>Host</label>
            <select value={host} onChange={(e) => setHost(e.target.value)} disabled={kind === "ephemeral"}>
              <option value="ec2">EC2</option>
              <option value="mac">Mac</option>
            </select>
          </div>
        </div>
        <div className="field">
          <label>Directory (durable)</label>
          <input
            className="mono"
            value={cwd}
            onChange={(e) => setCwd(e.target.value)}
            placeholder={host === "mac" ? "~/projects/…" : "/home/ubuntu/work/…"}
            disabled={kind === "ephemeral"}
          />
        </div>
        {err && <div className="note bad">{err}</div>}
        <div className="modal-actions">
          <button type="button" className="btn ghost" onClick={onClose}>
            Cancel
          </button>
          <button className="btn primary" disabled={busy || !goal.trim()}>
            Start
          </button>
        </div>
      </form>
    </>
  );
}
