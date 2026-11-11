import {
  Brain,
  CaretLeft,
  CaretRight,
  CheckCircle,
  Copy,
  Eye,
  EyeSlash,
  Keyboard,
  Question,
  SidebarSimple,
  Stop,
  Wrench,
} from "@phosphor-icons/react";
import { ClaudeLogin } from "./ClaudeLogin.tsx";
import { Fragment, useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent, type ReactNode } from "react";
import type { Api, Status, Task, TranscriptEntry } from "./api.ts";
import { HostIcon, hostName } from "./hosts.tsx";
import { Lightbox, Pictures, usePictures, type Picture } from "./pictures.tsx";
import { GAP, stamp } from "./Chat.tsx";
import { PRButton, PRDetails } from "./pr.tsx";
import { Button, ChatInput, duration, IconButton, Initial, Lozenge, Md, STATUS_WORD, StatusIcon, StickyScroll, usePoll, usePresence, Who, Resizer } from "./ui.tsx";

type Tab = "conversation" | "terminal" | "activity";

const INFO = "neo-panel-info";

/** One task as a page: its conversation, terminal and activity, with its properties beside them. */
export function TaskPanel({ api, task, onClose, onChanged, embedded }: { api: Api; task: Task; onClose: () => void; onChanged: () => void; embedded?: boolean }) {
  const durable = task.kind === "durable";
  const [tab, setTab] = useState<Tab>("conversation");
  const [note, setNote] = useState<string | null>(null);
  const toast = usePresence(note, 160);
  const [goalOpen, setGoalOpen] = useState(false);
  const [info, setInfo] = useState(() => {
    try {
      return localStorage.getItem(INFO) !== "0";
    } catch {
      return true;
    }
  });
  useEffect(() => {
    try {
      localStorage.setItem(INFO, info ? "1" : "0");
    } catch {}
  }, [info]);
  useEffect(() => {
    setTab("conversation");
    setNote(null);
    setGoalOpen(false);
  }, [task.id, durable]);
  useEffect(() => {
    if (!note) return;
    const t = setTimeout(() => setNote(null), 4000);
    return () => clearTimeout(t);
  }, [note]);
  useEffect(() => {
    const k = (e: KeyboardEvent) => {
      const typing = e.target instanceof HTMLElement && /^(TEXTAREA|INPUT|SELECT)$/.test(e.target.tagName);
      if (typing || e.metaKey || e.ctrlKey || e.altKey) return;
      if (e.key === "Escape" && !embedded) onClose();
    };
    addEventListener("keydown", k);
    return () => removeEventListener("keydown", k);
  }, [onClose, embedded]);

  const act = async (p: Promise<{ message: string }>) => {
    try {
      setNote((await p).message);
      onChanged();
    } catch (e) {
      setNote((e as Error).message);
    }
  };
  const copy = (text: string, what: string) => void navigator.clipboard.writeText(text).then(() => setNote(`Copied ${what}.`));
  const live = task.status === "running" || task.status === "blocked" || task.status === "queued";
  const tabs: { key: Tab; label: string }[] = durable
    ? [
        { key: "conversation", label: "Chat" },
        { key: "terminal", label: "Terminal" },
        { key: "activity", label: "Activity" },
      ]
    : [
        { key: "conversation", label: "Chat" },
        { key: "activity", label: "Activity" },
      ];
  const when = (iso: string | null) =>
    iso ? new Date(iso).toLocaleString([], { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" }) : "";
  const intro = (
    <div className="issue-intro">
      <h2 className="issue-title">{task.title ?? task.goal}</h2>
      {task.summary && <p className="issue-desc">{task.summary}</p>}
      {(task.summary || task.title) && (
        <>
          <button className="link" onClick={() => setGoalOpen(!goalOpen)} aria-expanded={goalOpen}>
            {goalOpen ? "Hide prompt" : "Show prompt"}
          </button>
          {goalOpen && <p className="issue-prompt">{task.goal}</p>}
        </>
      )}
    </div>
  );

  return (
    <section className={`issue ${embedded ? "embedded" : ""}`} aria-label={`Task ${task.id}`}>
      <header className="view-head issue-head">
        <IconButton label={embedded ? "Chats" : "Back (Esc)"} className="issue-back" onClick={onClose}>
          <CaretLeft size={16} />
        </IconButton>
        {!embedded && (
          <>
            <button className="crumb hide-sm" onClick={onClose}>
              {durable ? "Board" : "Quick jobs"}
            </button>
            <CaretRight size={10} className="crumb-sep hide-sm" />
          </>
        )}
        <StatusIcon status={task.status} />
        <span className="issue-key">#{task.id}</span>
        <span className="issue-head-title" title={task.goal}>
          {task.title ?? task.goal}
        </span>
        <nav className="tabs issue-tabs" role="tablist">
          {tabs.map((t) => (
            <button key={t.key} role="tab" aria-selected={tab === t.key} className={tab === t.key ? "on" : ""} onClick={() => setTab(t.key)}>
              {t.label}
            </button>
          ))}
        </nav>
        <div className="issue-actions">
          {/* While it works, the composer's stop button interrupts; the bar's is for the other tabs.
              A blocked agent is only waiting on an answer, so there is nothing to interrupt. */}
          {live && !(tab === "conversation" && task.status === "running") && !(durable && task.status === "blocked") && (
            <Button onClick={() => void act(api.stop(task.id))}>
              <Stop size={14} />
              <span className="btn-label">{task.status === "queued" ? "Cancel" : durable ? "Interrupt" : "Stop"}</span>
            </Button>
          )}
          {(task.status === "done" || task.status === "failed" || task.status === "stopped") && (
            <Button
              onClick={() =>
                void act(
                  api.hide(task.id, !task.hidden).then((r) => ({
                    message: r.ok
                      ? task.hidden
                        ? "Shown on the board again."
                        : "Hidden from the board."
                      : "Only finished tasks can be hidden.",
                  })),
                )
              }
            >
              {task.hidden ? <Eye size={14} /> : <EyeSlash size={14} />}
              <span className="btn-label">{task.hidden ? "Unhide" : "Hide"}</span>
            </Button>
          )}
          {task.pr && <PRButton pr={task.pr} />}
          {durable && task.window && (
            <Button
              variant={task.status === "awaiting" ? "primary" : "secondary"}
              onClick={() => confirm(`Mark task #${task.id} done and close its window?`) && void act(api.close(task.id))}
            >
              <CheckCircle size={14} />
              <span className="btn-label">{task.status === "done" ? "Close window" : "Mark done"}</span>
            </Button>
          )}
          {task.attach && (
            <IconButton label="Copy attach command" className="only-narrow" onClick={() => copy(task.attach!, "the attach command")}>
              <Copy size={15} />
            </IconButton>
          )}
          <IconButton label={info ? "Hide details" : "Show details"} className={`hide-narrow ${info ? "on" : ""}`} onClick={() => setInfo(!info)}>
            <SidebarSimple size={15} mirrored />
          </IconButton>
        </div>
      </header>
      {toast.value && (
        <div className={`toast ${toast.leaving ? "leaving" : ""}`} role="status">
          {toast.value}
        </div>
      )}

      <div className={`issue-grid ${info ? "" : "no-info"}`}>
        <div className="issue-main">
          {/* A blocked task's question, off the conversation tab, where it is already the
              latest message. One line; clicking it goes to the chat. */}
          {task.status === "blocked" && / is logged out on /.test(task.progress ?? "") && (
            <div className="callout login-callout">
              <span>{agentName(task)} is logged out on {task.host === "cloud" ? "the cloud user" : "the server"}.</span>
              <ClaudeLogin api={api} host={task.host} compact onDone={() => void api.message(task.id, "You're logged in again. Carry on where you left off.").then(onChanged)} />
            </div>
          )}
          {task.status === "blocked" && task.progress && tab !== "conversation" && !/ is logged out on /.test(task.progress) && (
            <button className="callout" title={`${durable ? agentName(task) : "The worker"} is waiting on you`} onClick={() => setTab("conversation")}>
              <Question size={14} weight="fill" />
              <span>{task.progress.replace(/^waiting on Hanz: /, "").replace(/\*\*/g, "")}</span>
            </button>
          )}
          {tab === "conversation" && (
            <Conversation api={api} task={task} intro={intro} onChanged={onChanged} onStop={() => void act(api.stop(task.id))} />
          )}
          {tab === "terminal" && <Terminal api={api} task={task} onNote={setNote} onChanged={onChanged} />}
          {tab === "activity" && <Activity api={api} task={task} />}
        </div>

        <aside className="props">
          <Resizer name="props" edge="left" min={220} max={420} />
          <Prop label="Status">
            <Lozenge status={task.status} />
          </Prop>
          <Prop label="Runs">
            {durable ? (
              <>
                <HostIcon host={task.host} size={14} />
                {agentName(task)} on {hostName(task.host)}
              </>
            ) : (
              "Quick job"
            )}
          </Prop>
          {task.pr && (
            <Prop label="Pull request" block>
              <PRDetails pr={task.pr} />
            </Prop>
          )}
          {durable && task.cwd && (
            <Prop label="Folder" block>
              <span className="mono">{task.cwd}</span>
            </Prop>
          )}
          <Prop label={task.finished_at ? "Finished" : task.started_at ? "Started" : "Queued"}>
            {when(task.finished_at ?? task.started_at ?? task.created_at)}
            {!task.finished_at && task.started_at && <span className="muted">· {duration(task.started_at)}</span>}
          </Prop>
          {task.attach && (
            <Prop label="Attach" block>
              <button className="copy-field mono" onClick={() => copy(task.attach!, "the attach command")} title="Copy">
                <span>{task.attach}</span>
                <Copy size={13} />
              </button>
            </Prop>
          )}
        </aside>
      </div>
    </section>
  );
}

function Prop({ label, block, children }: { label: string; block?: boolean; children: ReactNode }) {
  return (
    <div className="prop">
      <div className="prop-label">{label}</div>
      <div className={`prop-value ${block ? "block" : ""}`}>{children}</div>
    </div>
  );
}

type Block = { kind: "say"; e: TranscriptEntry } | { kind: "compact"; e: TranscriptEntry } | { kind: "steps"; items: TranscriptEntry[] };

/** Messages stay as messages; runs of tool calls, results and thinking fold into one step group. */
function toBlocks(entries: TranscriptEntry[]): Block[] {
  const out: Block[] = [];
  for (const e of entries) {
    if (e.kind === "text") out.push({ kind: "say", e });
    else if (e.kind === "compact") out.push({ kind: "compact", e });
    else {
      const last = out[out.length - 1];
      if (last?.kind === "steps") last.items.push(e);
      else out.push({ kind: "steps", items: [e] });
    }
  }
  return out;
}

function Conversation({
  api,
  task,
  intro,
  onChanged,
  onStop,
}: {
  api: Api;
  task: Task;
  intro: ReactNode;
  onChanged: () => void;
  onStop: () => void;
}) {
  const { data, error } = usePoll(() => api.transcript(task.id), 2500, `t${task.id}`);
  const [pending, setPending] = useState<{ text: string; at: number; pictures: Picture[] }[]>([]);
  const pics = usePictures();
  const [viewing, setViewing] = useState<string | null>(null);
  const closeViewer = useCallback(() => setViewing(null), []);
  // A sent message shows at once, and drops out when the transcript has it. Matched by text
  // and time, not by counting: the transcript is only the last 200 entries.
  const shown = pending.filter((p) => !data?.some((e) => landed(e, p)));
  const blocks = useMemo(() => toBlocks(data ?? []), [data]);
  const working = task.status === "running";
  const durable = task.kind === "durable";
  // The transcript only has finished messages; the reply being written comes off the agent's screen.
  const streaming = durable && working;
  const { data: draftData } = usePoll(
    () => (streaming ? api.draft(task.id) : Promise.resolve({ text: "" })),
    1000,
    `d${task.id}-${streaming}`,
  );
  const draft = streaming ? unfinished(draftData?.text ?? "", data ?? []) : "";
  const who = durable ? agentName(task) : "Worker";
  // Durable tasks take messages while their window is open; quick jobs only while running or blocked.
  const canSend = durable ? !!task.window : task.status === "running" || task.status === "blocked";

  return (
    <div className={`convo ${pics.dragging ? "dragging" : ""}`} {...(canSend ? pics.drop : {})}>
      <StickyScroll watch={`${data?.length}-${shown.length}-${draft.length}`} className="convo-scroll">
        <div className="thread">
          {intro}
          {!data && !error && <p className="quiet">Loading…</p>}
          {error && error !== "auth" && <p className="quiet">{error}</p>}
          {blocks.map((b, i) => {
            if (b.kind === "compact") return <Compacted key={i} e={b.e} />;
            const top = b.kind === "say" ? stampAt(b.e.ts, prevTs(blocks, i)) : null;
            const agent = b.kind === "steps" || b.e.role === "assistant";
            const head = agent && (!!top || !agentBefore(blocks, i)) ? <Who avatar={<Initial name={who} />} name={who} time={timeOf(b)} /> : null;
            return (
              <Fragment key={i}>
                {top && <div className="stamp">{top}</div>}
                {head}
                {b.kind === "steps" ? <Steps items={b.items} live={working && i === blocks.length - 1} /> : <Say e={b.e} api={api} onOpen={setViewing} />}
              </Fragment>
            );
          })}
          {shown.map((p, i) => (
            <div key={`p${i}`} className="msg you pending">
              <Pictures api={api} local={p.pictures} onOpen={setViewing} />
              {p.text && <div className="msg-text">{p.text}</div>}
            </div>
          ))}
          {draft && !agentBefore(blocks, blocks.length) && <Who avatar={<Initial name={who} />} name={who} />}
          {draft && (
            <div className="msg agent">
              <div className="msg-text">
                <Md>{draft}</Md>
              </div>
            </div>
          )}
          {working && <div className="thinking-line">{durable ? who : "The worker"} is working…</div>}
        </div>
      </StickyScroll>
      <div className="thread compose">
        {canSend && pics.problemLine}
        {canSend && pics.input}
        {canSend ? (
          <ChatInput
            ready={pics.pictures.length > 0}
            onPasteFiles={(files) => void pics.attach(files)}
            // While it works, an empty box offers to interrupt (Esc does too); typing steers instead.
            onStop={working ? onStop : undefined}
            stopLabel={durable ? `Interrupt ${who} (Esc)` : "Stop the worker (Esc)"}
            above={pics.tray}
            leading={pics.button}
            placeholder={
              !durable
                ? task.status === "blocked"
                  ? "Answer the worker…"
                  : "Steer the worker…"
                : task.status === "blocked"
                  ? `Answer ${who}…`
                  : task.status === "awaiting"
                    ? `Tell ${who} what to do next…`
                    : `Message ${who}…`
            }
            onSend={async (text) => {
              const sending = pics.take();
              const entry = { text, at: Date.now(), pictures: sending };
              setPending((p) => [...p, entry]);
              await api.message(task.id, text, sending.length ? sending.map((x) => x.data) : undefined).catch((e: Error) => {
                setPending((p) => p.filter((x) => x !== entry));
                pics.restore(sending, `Not sent: ${e.message}`);
              });
              onChanged();
            }}
          />
        ) : (
          <p className="quiet closed">{durable ? "This task's window is closed." : "This quick job has ended."}</p>
        )}
      </div>
      {viewing && <Lightbox url={viewing} onClose={closeViewer} />}
    </div>
  );
}

const plain = (s: string) => s.replace(/\s+/g, " ").trim();
const letters = (s: string) => s.toLowerCase().replace(/[^a-z0-9]/g, "");

/** Whether a transcript entry is the message sent at p.at (a minute's grace for clock skew). */
function landed(e: TranscriptEntry, p: { text: string; at: number }) {
  if (e.role !== "user" || e.kind !== "text" || !e.ts || Date.parse(e.ts) < p.at - 60_000) return false;
  return p.text.trim() ? plain(e.text) === plain(p.text) : !!e.images?.length;
}

/** The draft, unless the transcript already has it as the latest reply. The screen shows
 *  markdown rendered, so compare letters only. */
function unfinished(draft: string, entries: TranscriptEntry[]) {
  const head = letters(draft).slice(0, 80);
  if (!head) return "";
  const last = [...entries].reverse().find((e) => e.role === "assistant" && e.kind === "text");
  return last && letters(last.text).includes(head) ? "" : draft;
}

/** The previous message's time (steps don't count), for deciding on a stamp. */
function prevTs(blocks: Block[], i: number): string | null {
  for (let j = i - 1; j >= 0; j--) {
    const b = blocks[j];
    if (b.kind === "say") return b.e.ts;
  }
  return null;
}

/** Whether the block before i is the agent's (its steps or its reply), so i continues its run. */
function agentBefore(blocks: Block[], i: number): boolean {
  const b = blocks[i - 1];
  if (!b) return false;
  return b.kind === "steps" || (b.kind === "say" && b.e.role === "assistant");
}

function timeOf(b: Block): string | null {
  const ts = b.kind === "steps" ? b.items[0]?.ts : b.e.ts;
  return ts ? new Date(ts).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" }) : null;
}

/** A stamp above a message that starts a new burst. */
function stampAt(ts: string | null, prev: string | null) {
  if (!ts) return null;
  if (prev && Date.parse(ts) - Date.parse(prev) < GAP) return null;
  return stamp(new Date(ts));
}

function Say({ e, api, onOpen }: { e: TranscriptEntry; api: Api; onOpen: (url: string) => void }) {
  const [more, setMore] = useState(false);
  const you = e.role === "user";
  // neo's first prompt ends with standing instructions for the agent; the goal is what matters here.
  const text = you ? e.text.replace(/\n+You are durable task #\d+[\s\S]*$/, "") : e.text;
  const long = you && text.length > 700;
  return (
    <div
      className={`msg ${you ? "you" : "agent"}`}
      title={e.ts ? new Date(e.ts).toLocaleString([], { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" }) : undefined}
    >
      <Pictures api={api} ids={e.images} onOpen={onOpen} />
      {(text || !e.images?.length) && (
        <div className="msg-text">
          {you ? long && !more ? `${text.slice(0, 600)}…` : text : <Md>{text}</Md>}
          {long && (
            <button className="link" onClick={() => setMore(!more)}>
              {more ? "Show less" : "Show all"}
            </button>
          )}
        </div>
      )}
    </div>
  );
}

/** The agent compacted its context here; its summary opens on click. */
function Compacted({ e }: { e: TranscriptEntry }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="compacted">
      <button className="compacted-line" onClick={() => setOpen(!open)} aria-expanded={open}>
        Conversation compacted{e.ts ? ` · ${new Date(e.ts).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })}` : ""}
      </button>
      {open && (
        <div className="compacted-text">
          <Md>{e.text}</Md>
        </div>
      )}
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
        <span>
          {tools.length ? `${tools.length} step${tools.length === 1 ? "" : "s"}` : "Thinking"}
          {names.length > 0 && <span className="muted"> · {names.slice(0, 4).join(", ")}</span>}
        </span>
        <CaretRight size={10} className="caret" />
        {live && latest && !open && <span className="steps-now">{latest.text.slice(0, 90)}</span>}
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
  const icon = s.kind === "tool" ? <Wrench size={12} /> : s.kind === "thinking" ? <Brain size={12} /> : null;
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

export const agentName = (t: Task) => t.agent_name ?? "Claude";

const panes = (t: Task) =>
  [
    { n: 0, label: agentName(t), hint: `Message ${agentName(t)}…` },
    { n: 1, label: "Shell", hint: "Run a command in the task's shell…" },
    { n: 2, label: "Dev server", hint: "Start a dev server, e.g. npm run dev…" },
  ] as const;

/** The keys on the terminal's key bar: the ones interactive prompts and agents want. */
const KEY_BAR: { key: string; label: string; title: string }[] = [
  { key: "ctrl+c", label: "Ctrl+C", title: "Interrupt (Ctrl+C)" },
  { key: "escape", label: "Esc", title: "Escape" },
  { key: "tab", label: "Tab", title: "Tab" },
  { key: "up", label: "↑", title: "Up" },
  { key: "down", label: "↓", title: "Down" },
  { key: "enter", label: "Enter", title: "Enter" },
];

const NAMED_KEYS: Record<string, string> = {
  Enter: "enter",
  Escape: "escape",
  Tab: "tab",
  Backspace: "backspace",
  Delete: "delete",
  Insert: "insert",
  ArrowUp: "up",
  ArrowDown: "down",
  ArrowLeft: "left",
  ArrowRight: "right",
  Home: "home",
  End: "end",
  PageUp: "pageup",
  PageDown: "pagedown",
  " ": "space",
};

/** A keyboard event as the daemon's key name or literal text; null when it is the browser's
 *  (Cmd+C to copy, Shift alone, F5 to reload). */
function keyFor(e: ReactKeyboardEvent): string | null {
  if (e.metaKey || e.nativeEvent.isComposing) return null;
  const named = NAMED_KEYS[e.key] ?? (/^F([1-9]|1[0-2])$/.test(e.key) ? e.key.toLowerCase() : null);
  if (named) {
    if (e.key.startsWith("F") && !e.ctrlKey && !e.altKey) return null;
    return `${e.ctrlKey ? "ctrl+" : ""}${e.altKey ? "alt+" : ""}${e.shiftKey && named !== "space" ? "shift+" : ""}${named}`;
  }
  if (e.key.length !== 1) return null;
  if (e.ctrlKey || e.altKey) return `${e.ctrlKey ? "ctrl+" : ""}${e.altKey ? "alt+" : ""}${e.key.toLowerCase()}`;
  return e.key;
}

function Terminal({ api, task, onNote, onChanged }: { api: Api; task: Task; onNote: (s: string) => void; onChanged: () => void }) {
  const [pane, setPane] = useState(0);
  const { data, error, refresh } = usePoll(() => api.screen(task.id, pane), 1500, `s${task.id}-${pane}`);
  const screen = (data?.screen ?? "").replace(/\s+$/, "");
  const [typing, setTyping] = useState(false);
  const termRef = useRef<HTMLDivElement>(null);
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
  // Keys go out in order, one request per batch: what piles up while a request is in
  // flight (a quickly typed word) leaves together.
  const queue = useRef<string[]>([]);
  const flushing = useRef(false);
  const press = (...keys: string[]) => {
    queue.current.push(...keys);
    if (flushing.current) return;
    flushing.current = true;
    void (async () => {
      try {
        while (queue.current.length) {
          const batch = queue.current.splice(0);
          await api.keys(task.id, pane, batch);
        }
        onChanged();
        setTimeout(refresh, 300);
      } catch (e) {
        queue.current = [];
        onNote((e as Error).message);
      } finally {
        flushing.current = false;
      }
    })();
  };
  const onKey = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (!task.window) return;
    const k = keyFor(e);
    if (k === null) return;
    // Ours, not the panel's (Escape closes it) or the board's (c, /, g).
    e.preventDefault();
    e.stopPropagation();
    press(k);
  };
  return (
    <div className="term" ref={termRef}>
      <div className="tabs" role="tablist">
        {panes(task).map((p) => (
          <button key={p.n} role="tab" aria-selected={pane === p.n} className={pane === p.n ? "on" : ""} onClick={() => setPane(p.n)}>
            {p.label}
          </button>
        ))}
      </div>
      <StickyScroll
        watch={screen}
        className={`term-screen ${typing ? "typing" : ""}`}
        tabIndex={task.window ? 0 : undefined}
        onKeyDown={onKey}
        onFocus={() => setTyping(true)}
        onBlur={() => setTyping(false)}
        title={task.window ? "Click, then type: keys go straight to this pane" : undefined}
      >
        <pre>{error ? error : data ? screen || (pane === 2 ? "No dev server running." : "(blank)") : "…"}</pre>
      </StickyScroll>
      {task.window && (
        <div className="term-keys" role="toolbar" aria-label="Keys">
          {KEY_BAR.map((k) => (
            <button key={k.key} type="button" className="key" title={k.title} onClick={() => press(k.key)}>
              {k.label}
            </button>
          ))}
          <span className="term-keys-hint">{typing ? `Typing into ${pane === 0 ? panes(task)[0].label : panes(task)[pane]!.label.toLowerCase()}` : ""}</span>
          <IconButton label="Type keys directly" className="small" onClick={() => termRef.current?.querySelector<HTMLElement>(".term-screen")?.focus()}>
            <Keyboard size={14} />
          </IconButton>
        </div>
      )}
      {task.window ? (
        <ChatInput
          key={pane}
          mono
          placeholder={panes(task)[pane]!.hint}
          onSend={send}
          onSendRaw={(text) => press(text)}
          trailing={
            pane === 2 && screen ? (
              <IconButton label="Stop the dev server" onClick={() => void send("")}>
                <Stop size={14} />
              </IconButton>
            ) : undefined
          }
        />
      ) : (
        <p className="quiet closed">This task's window is closed.</p>
      )}
    </div>
  );
}

const EVENT_WORD: Record<string, string> = { status: "Status", progress: "Progress", steer: "You / neo", message: "Note" };

function Activity({ api, task }: { api: Api; task: Task }) {
  const { data } = usePoll(() => api.task(task.id), 3000, `a${task.id}`);
  const events = data?.events ?? [];
  return (
    <div className="convo">
      <StickyScroll watch={events.length} className="convo-scroll">
        <div className="thread">
          {task.context && (
            <div className="comment">
              <div className="comment-who">Context from the chat</div>
              <div className="comment-body">{task.context}</div>
            </div>
          )}
          <ol className="events">
            {events.map((e) => (
              <li key={e.id}>
                <span className="ev-dot" />
                <span className="ev-text">
                  <b>{EVENT_WORD[e.kind] ?? e.kind}</b> {e.kind === "status" ? (STATUS_WORD[e.text as Status] ?? e.text) : e.text}
                  <span className="ev-ts"> · {new Date(e.ts).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })}</span>
                </span>
              </li>
            ))}
          </ol>
          {(task.result || task.error) && (
            <div className="comment">
              <div className={`comment-who ${task.error ? "bad" : ""}`}>{task.error ? "Error" : "Result"}</div>
              <div className="comment-body">{task.error ? task.error : <Md>{task.result!}</Md>}</div>
            </div>
          )}
        </div>
      </StickyScroll>
    </div>
  );
}
