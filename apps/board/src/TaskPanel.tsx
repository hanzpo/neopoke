import { Brain, CaretRight, ChatCircleText, CheckCircle, Copy, ListBullets, Stop, TerminalWindow, Wrench, X } from "@phosphor-icons/react";
import { useEffect, useMemo, useState, type ReactNode } from "react";
import type { Api, Task, TranscriptEntry } from "./api.ts";
import { ago, ChatInput, Dot, IconButton, Md, STATUS_WORD, StickyScroll, usePoll } from "./ui.tsx";

type Tab = "conversation" | "terminal" | "activity";

export function TaskPanel({ api, task, onClose, onChanged }: { api: Api; task: Task; onClose: () => void; onChanged: () => void }) {
  const durable = task.kind === "durable";
  const [tab, setTab] = useState<Tab>(durable ? "conversation" : "activity");
  const [note, setNote] = useState<string | null>(null);
  const [goalOpen, setGoalOpen] = useState(false);
  useEffect(() => {
    setTab(durable ? "conversation" : "activity");
    setNote(null);
    setGoalOpen(false);
  }, [task.id, durable]);
  useEffect(() => {
    if (!note) return;
    const t = setTimeout(() => setNote(null), 4000);
    return () => clearTimeout(t);
  }, [note]);
  useEffect(() => {
    // Escape closes the panel, but never while typing.
    const k = (e: KeyboardEvent) => {
      const typing = e.target instanceof HTMLElement && /^(TEXTAREA|INPUT|SELECT)$/.test(e.target.tagName);
      if (e.key === "Escape" && !typing) onClose();
    };
    addEventListener("keydown", k);
    return () => removeEventListener("keydown", k);
  }, [onClose]);

  const act = async (p: Promise<{ message: string }>) => {
    try {
      setNote((await p).message);
      onChanged();
    } catch (e) {
      setNote((e as Error).message);
    }
  };
  const live = task.status === "running" || task.status === "blocked" || task.status === "queued";
  const tabs: { key: Tab; label: string; icon: ReactNode }[] = durable
    ? [
        { key: "conversation", label: "conversation", icon: <ChatCircleText size={16} /> },
        { key: "terminal", label: "terminal", icon: <TerminalWindow size={16} /> },
        { key: "activity", label: "activity", icon: <ListBullets size={16} /> },
      ]
    : [{ key: "activity", label: "activity", icon: <ListBullets size={16} /> }];

  return (
    <aside className="panel glass" aria-label={`task ${task.id}`}>
      <header className="panel-head">
        <div className="panel-meta">
          <Dot status={task.status} />
          <span>{STATUS_WORD[task.status]}</span>
          <span className="sep">·</span>
          <span>#{task.id}</span>
          <span className="sep">·</span>
          <span>{durable ? `claude on ${task.host === "mac" ? "mac" : "ec2"}` : "quick job"}</span>
          <span className="sep">·</span>
          <span>{ago(task.started_at ?? task.created_at)}</span>
        </div>
        <div className="panel-tools">
          {task.attach && (
            <IconButton
              label="copy attach command"
              onClick={() => void navigator.clipboard.writeText(task.attach!).then(() => setNote("attach command copied."))}
            >
              <Copy size={18} />
            </IconButton>
          )}
          {live && (
            <IconButton label={durable ? "interrupt claude" : "stop"} onClick={() => void act(api.stop(task.id))}>
              <Stop size={18} />
            </IconButton>
          )}
          {durable && task.tmux && (
            <IconButton
              label="done: close the window"
              onClick={() => confirm(`close task #${task.id} and kill its window?`) && void act(api.close(task.id))}
            >
              <CheckCircle size={18} />
            </IconButton>
          )}
          <IconButton label="close panel" onClick={onClose}>
            <X size={18} />
          </IconButton>
        </div>
      </header>

      <button
        className={`panel-goal ${goalOpen ? "open" : ""}`}
        onClick={() => setGoalOpen(!goalOpen)}
        title={goalOpen ? "collapse" : "expand"}
      >
        {task.goal}
      </button>
      {task.cwd && <div className="panel-cwd mono">{task.cwd}</div>}
      {task.status === "blocked" && (
        <div className="blocker">
          <span className="blocker-label">claude is waiting on you</span>
          <span>{task.progress?.replace(/^waiting on Hanz: /, "")}</span>
        </div>
      )}
      {note && <div className="toast">{note}</div>}

      {tabs.length > 1 && (
        <nav className="tabs" role="tablist">
          {tabs.map((t) => (
            <button
              key={t.key}
              role="tab"
              aria-selected={tab === t.key}
              className={`tab ${tab === t.key ? "on" : ""}`}
              onClick={() => setTab(t.key)}
            >
              {t.icon}
              {t.label}
            </button>
          ))}
        </nav>
      )}

      <div className="panel-body">
        {tab === "conversation" && <Conversation api={api} task={task} onChanged={onChanged} />}
        {tab === "terminal" && <Terminal api={api} task={task} onNote={setNote} onChanged={onChanged} />}
        {tab === "activity" && <Activity api={api} task={task} onChanged={onChanged} />}
      </div>
    </aside>
  );
}

type Block = { kind: "say"; e: TranscriptEntry } | { kind: "steps"; items: TranscriptEntry[] };

/** Messages stay as messages; runs of tool calls, results and thinking fold into one step group. */
function toBlocks(entries: TranscriptEntry[]): Block[] {
  const out: Block[] = [];
  for (const e of entries) {
    if (e.kind === "text") out.push({ kind: "say", e });
    else {
      const last = out[out.length - 1];
      if (last?.kind === "steps") last.items.push(e);
      else out.push({ kind: "steps", items: [e] });
    }
  }
  return out;
}

function Conversation({ api, task, onChanged }: { api: Api; task: Task; onChanged: () => void }) {
  const { data, error } = usePoll(() => api.transcript(task.id), 2500, `t${task.id}`);
  const [pending, setPending] = useState<{ text: string; base: number }[]>([]);
  const said = data?.filter((e) => e.role === "user" && e.kind === "text").length ?? 0;
  // A sent message shows at once, and drops out when the transcript has caught up with it.
  const shown = pending.filter((p) => said <= p.base);
  const blocks = useMemo(() => toBlocks(data ?? []), [data]);
  const working = task.status === "running";

  return (
    <div className="convo">
      <StickyScroll watch={`${data?.length}-${shown.length}`} className="convo-scroll">
        {!data && !error && <p className="quiet">loading the conversation…</p>}
        {error && error !== "auth" && <p className="quiet">{error}</p>}
        {data && !data.length && !shown.length && <p className="quiet">nothing yet. the conversation shows up once claude has started.</p>}
        {blocks.map((b, i) =>
          b.kind === "say" ? <Say key={i} e={b.e} /> : <Steps key={i} items={b.items} live={working && i === blocks.length - 1} />,
        )}
        {shown.map((p, i) => (
          <div key={`p${i}`} className="say you pending">
            <div className="say-who">you</div>
            <div className="say-text">{p.text}</div>
          </div>
        ))}
        {working && <div className="thinking-line">claude is working</div>}
      </StickyScroll>
      {task.tmux ? (
        <ChatInput
          placeholder={task.status === "blocked" ? "answer claude…" : "message claude…"}
          onSend={async (text) => {
            setPending((p) => [...p, { text, base: said }]);
            await api.message(task.id, text).catch(() => {});
            onChanged();
          }}
        />
      ) : (
        <p className="quiet closed">this task's window is closed.</p>
      )}
    </div>
  );
}

function Say({ e }: { e: TranscriptEntry }) {
  const [more, setMore] = useState(false);
  const you = e.role === "user";
  // neo's first prompt ends with standing instructions for Claude; the goal is what matters here.
  const text = you ? e.text.replace(/\n+You are durable task #\d+[\s\S]*$/, "") : e.text;
  const long = you && text.length > 700;
  return (
    <div className={`say ${you ? "you" : "claude"}`}>
      <div className="say-who">
        {you ? "you / neo" : "claude"}
        {e.ts && <span className="say-ts">{new Date(e.ts).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })}</span>}
      </div>
      <div className="say-text">
        {you ? long && !more ? `${text.slice(0, 600)}…` : text : <Md>{text}</Md>}
        {long && (
          <button className="link" onClick={() => setMore(!more)}>
            {more ? "show less" : "show all"}
          </button>
        )}
      </div>
    </div>
  );
}

function Steps({ items, live }: { items: TranscriptEntry[]; live: boolean }) {
  const [open, setOpen] = useState(false);
  const tools = items.filter((i) => i.kind === "tool");
  const names = [...new Set(tools.map((t) => t.text.split(" ")[0]))];
  const latest = tools[tools.length - 1];
  return (
    <div className={`steps ${open ? "open" : ""}`}>
      <button className="steps-head" onClick={() => setOpen(!open)} aria-expanded={open}>
        <CaretRight size={12} className="caret" />
        <span>
          {tools.length ? `${tools.length} step${tools.length === 1 ? "" : "s"}` : "thinking"}
          {names.length > 0 && <span className="muted"> · {names.slice(0, 4).join(", ")}</span>}
        </span>
        {live && latest && !open && <span className="steps-now mono">{latest.text.slice(0, 90)}</span>}
      </button>
      {open && (
        <div className="steps-body">
          {items.map((s, i) => (
            <Step key={i} s={s} />
          ))}
        </div>
      )}
    </div>
  );
}

function Step({ s }: { s: TranscriptEntry }) {
  const [full, setFull] = useState(false);
  const name = s.kind === "tool" ? s.text.split(" ")[0] : s.kind;
  const body = s.kind === "tool" ? s.text.slice(name!.length + 1) : s.text;
  const icon = s.kind === "tool" ? <Wrench size={13} /> : s.kind === "thinking" ? <Brain size={13} /> : null;
  return (
    <button className={`step step-${s.kind}`} onClick={() => setFull(!full)}>
      <span className="step-name">
        {icon}
        {name}
      </span>
      <span className={`step-text mono ${full ? "full" : ""}`}>{body || "(empty)"}</span>
    </button>
  );
}

const PANES = [
  { n: 0, label: "claude", hint: "message claude…" },
  { n: 1, label: "shell", hint: "run a command in the task's shell…" },
  { n: 2, label: "dev server", hint: "start a dev server, e.g. npm run dev…" },
] as const;

function Terminal({ api, task, onNote, onChanged }: { api: Api; task: Task; onNote: (s: string) => void; onChanged: () => void }) {
  const [pane, setPane] = useState(0);
  const { data, error, refresh } = usePoll(() => api.screen(task.id, pane), 1500, `s${task.id}-${pane}`);
  const screen = (data?.screen ?? "").replace(/\s+$/, "");
  const send = async (text: string) => {
    try {
      const r =
        pane === 0 ? await api.message(task.id, text) : pane === 1 ? await api.shell(task.id, text) : await api.dev(task.id, text || null);
      onNote(r.message);
      onChanged();
      setTimeout(refresh, 400);
    } catch (e) {
      onNote((e as Error).message);
    }
  };
  return (
    <div className="term">
      <div className="segmented" role="tablist">
        {PANES.map((p) => (
          <button key={p.n} role="tab" aria-selected={pane === p.n} className={pane === p.n ? "on" : ""} onClick={() => setPane(p.n)}>
            {p.label}
          </button>
        ))}
      </div>
      <StickyScroll watch={screen} className="term-screen">
        <pre>{error ? error : data ? screen || (pane === 2 ? "no dev server running." : "(blank)") : "…"}</pre>
      </StickyScroll>
      {task.tmux ? (
        <ChatInput
          key={pane}
          mono
          placeholder={PANES[pane]!.hint}
          onSend={send}
          trailing={
            pane === 2 && screen ? (
              <IconButton label="stop the dev server" onClick={() => void send("")}>
                <Stop size={18} />
              </IconButton>
            ) : undefined
          }
        />
      ) : (
        <p className="quiet closed">this task's window is closed.</p>
      )}
    </div>
  );
}

function Activity({ api, task, onChanged }: { api: Api; task: Task; onChanged: () => void }) {
  const { data } = usePoll(() => api.task(task.id), 3000, `a${task.id}`);
  const events = data?.events ?? [];
  const steerable = task.kind === "ephemeral" && (task.status === "running" || task.status === "blocked");
  return (
    <div className="convo">
      <StickyScroll watch={events.length} className="convo-scroll">
        {task.context && (
          <div className="say you">
            <div className="say-who">context from the chat</div>
            <div className="say-text">{task.context}</div>
          </div>
        )}
        <ol className="events">
          {events.map((e) => (
            <li key={e.id}>
              <span className="ev-ts">{new Date(e.ts).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })}</span>
              <span className="ev-kind">{e.kind}</span>
              <span className="ev-text">{e.text}</span>
            </li>
          ))}
        </ol>
        {(task.result || task.error) && (
          <div className={`say claude ${task.error ? "bad" : ""}`}>
            <div className="say-who">{task.error ? "error" : "result"}</div>
            <div className="say-text">{task.error ? task.error : <Md>{task.result!}</Md>}</div>
          </div>
        )}
      </StickyScroll>
      {steerable && (
        <ChatInput
          placeholder={task.status === "blocked" ? "answer the worker…" : "steer the worker…"}
          onSend={async (text) => {
            await api.message(task.id, text).catch(() => {});
            onChanged();
          }}
        />
      )}
    </div>
  );
}
