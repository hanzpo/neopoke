import {
  Brain,
  CaretLeft,
  CaretRight,
  CheckCircle,
  Copy,
  Eye,
  EyeSlash,
  FolderSimple,
  GitBranch,
  Play,
  Question,
  SidebarSimple,
  Stop,
  Trash,
  Wrench,
} from "@phosphor-icons/react";
import { ClaudeLogin } from "./ClaudeLogin.tsx";
import { Fragment, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { Api, Status, Task, TranscriptEntry } from "./api.ts";
import { HostIcon, hostName } from "./hosts.tsx";
import { Lightbox, Pictures, usePictures, type Picture } from "./pictures.tsx";
import { GAP, stamp } from "./Chat.tsx";
import { PRButton, PRDetails } from "./pr.tsx";
import { Button, ChatInput, duration, IconButton, Initial, isFinished, Lozenge, Md, STATUS_WORD, StatusIcon, StickyScroll, toast, Who, Resizer, agentName, askOf } from "./ui.tsx";
import { shortTime, shortDateTime } from "./dates.ts";
import { toLoadError, useAction, useEscape, usePending, useResource, useStored } from "./hooks.ts";
import { useResolvedTheme } from "./prefs.ts";

type Tab = "conversation" | "terminal" | "activity";

const INFO = "neo-panel-info";

/** One task as a page: its conversation, terminal and activity, with its properties beside them. */
export function TaskPanel({
  api,
  task,
  onClose,
  onChanged,
  onOpenProject,
  embedded,
}: {
  api: Api;
  task: Task;
  onClose: () => void;
  onChanged: () => void;
  onOpenProject?: (repo: string) => void;
  embedded?: boolean;
}) {
  const durable = task.kind === "durable";
  const isBacklog = task.status === "backlog";
  const [tab, setTab] = useState<Tab>("conversation");
  const setNote = (text: string) => toast({ text });
  const [goalOpen, setGoalOpen] = useState(false);
  const [draftGoal, setDraftGoal] = useState(task.goal);
  const [info, setInfo] = useStored(INFO, true);
  useEscape(onClose, !embedded, { page: true });

  // Stop, close and the rest: one at a time, so a double click sends one request.
  const action = useAction(async (call: () => Promise<{ message: string }>) => {
    try {
      setNote((await call()).message);
      onChanged();
    } catch (e) {
      setNote(toLoadError(e).message);
    }
  });
  const act = (call: () => Promise<{ message: string }>) => void action.run(call);
  const copy = (text: string, what: string) =>
    void navigator.clipboard.writeText(text).then(
      () => setNote(`Copied ${what}.`),
      () => setNote(`Couldn't copy ${what}.`),
    );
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
  const when = (iso: string | null) => (iso ? shortDateTime(iso) : "");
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
              {durable ? "Agents" : "Quick jobs"}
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
          {isBacklog && (
            <>
              <Button variant="primary" disabled={action.busy} onClick={() => act(() => api.startTask(task.id).then(() => ({ message: `Started #${task.id}` })))}>
                <Play size={14} weight="fill" />
                <span className="btn-label">Start agent</span>
              </Button>
              <Button
                disabled={action.busy}
                onClick={() =>
                  confirm(`Delete backlog task #${task.id}?`) &&
                  void api.deleteTask(task.id).then(
                    () => {
                      onChanged();
                      onClose();
                    },
                    (e) => setNote(toLoadError(e).message),
                  )
                }
              >
                <Trash size={14} />
                <span className="btn-label">Delete</span>
              </Button>
            </>
          )}
          {/* While it works, the composer's stop button interrupts; the bar's is for the other tabs.
              A blocked agent is only waiting on an answer, so there is nothing to interrupt. */}
          {live && !(tab === "conversation" && task.status === "running") && !(durable && task.status === "blocked") && (
            <Button onClick={() => act(() => api.stop(task.id))}>
              <Stop size={14} />
              <span className="btn-label">{task.status === "queued" ? "Cancel" : durable ? "Interrupt" : "Stop"}</span>
            </Button>
          )}
          {(task.status === "done" || task.status === "failed" || task.status === "stopped") && (
            <Button
              onClick={() =>
                act(() =>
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
              onClick={() => confirm(`Mark task #${task.id} done and close its window?`) && act(() => api.close(task.id))}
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

      <div className={`issue-grid ${info ? "" : "no-info"}`}>
        <div className="issue-main">
          {/* A blocked task's question, off the conversation tab, where it is already the
              latest message. One line; clicking it goes to the chat. */}
          {task.status === "blocked" && / is logged out on /.test(task.progress ?? "") && (
            <div className="callout login-callout">
              <span>{agentName(task)} is logged out on the server.</span>
              <ClaudeLogin api={api} host={task.host} compact onDone={() => void api.message(task.id, "You're logged in again. Carry on where you left off.").then(onChanged)} />
            </div>
          )}
          {task.status === "blocked" && task.progress && tab !== "conversation" && !/ is logged out on /.test(task.progress) && (
            <button className="callout" title={`${durable ? agentName(task) : "The worker"} is waiting on you`} onClick={() => setTab("conversation")}>
              <Question size={14} weight="fill" />
              <span>{(askOf(task) ?? task.progress).replace(/\*\*/g, "")}</span>
            </button>
          )}
          {tab === "conversation" && isBacklog && (
            <div className="thread backlog-editor">
              <label className="prop-label">Task prompt</label>
              <textarea
                rows={8}
                value={draftGoal}
                onChange={(e) => setDraftGoal(e.target.value)}
                placeholder="Describe what the agent should do"
              />
              <div className="backlog-editor-bar">
                <Button
                  variant="secondary"
                  disabled={action.busy || !draftGoal.trim() || draftGoal.trim() === task.goal.trim()}
                  onClick={() => act(() => api.editTask(task.id, { goal: draftGoal.trim() }).then(() => ({ message: "Saved changes" })))}
                >
                  Save prompt
                </Button>
                <Button
                  variant="primary"
                  disabled={action.busy}
                  onClick={() =>
                    act(async () => {
                      if (draftGoal.trim() && draftGoal.trim() !== task.goal.trim()) {
                        await api.editTask(task.id, { goal: draftGoal.trim() });
                      }
                      await api.startTask(task.id);
                      return { message: `Started #${task.id}` };
                    })
                  }
                >
                  <Play size={14} weight="fill" />
                  Start agent
                </Button>
              </div>
            </div>
          )}
          {tab === "conversation" && !isBacklog && (
            <Conversation api={api} task={task} intro={intro} onChanged={onChanged} onStop={() => act(() => api.stop(task.id))} />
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
          {durable && task.repo && (
            <Prop label="Repository">
              <FolderSimple size={14} />
              {onOpenProject ? (
                <button className="link" onClick={() => onOpenProject(task.repo!)}>
                  {task.repo}
                </button>
              ) : (
                <a href={`https://github.com/${task.repo}`} target="_blank" rel="noreferrer">
                  {task.repo}
                </a>
              )}
            </Prop>
          )}
          {durable && task.branch && (
            <Prop label="Branch">
              <GitBranch size={14} />
              <span className="mono">{task.branch}</span>
            </Prop>
          )}
          {task.pr && (
            <Prop label="Pull request" block>
              <PRDetails pr={task.pr} />
            </Prop>
          )}
          {durable && task.worktree_state === "kept" && (
            <Prop label="Worktree" block>
              <p className="muted" style={{ marginBottom: 6 }}>
                Kept because of uncommitted or unpushed changes.
              </p>
              <Button
                variant="secondary"
                disabled={action.busy}
                onClick={() => confirm(`Remove kept worktree for #${task.id}? Unpushed changes will be lost.`) && act(() => api.removeWorktree(task.id))}
              >
                <Trash size={13} />
                Remove worktree
              </Button>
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
  const active = !!task.window || !isFinished(task.status);
  const { data, error } = useResource((signal) => api.transcript(task.id, signal), { key: `t${task.id}`, every: active ? 2500 : 0 });
  const pics = usePictures();
  const [viewing, setViewing] = useState<string | null>(null);
  const closeViewer = useCallback(() => setViewing(null), []);
  // A sent message shows at once, and drops out when the transcript has it. Matched by text
  // and time, not by counting: the transcript is only the last 200 entries.
  const { shown, send } = usePending(`task-${task.id}`, data, landed);
  const blocks = useMemo(() => toBlocks(data ?? []), [data]);
  const working = task.status === "running";
  const durable = task.kind === "durable";
  // The transcript only has finished messages; the reply being written comes off the agent's screen.
  const streaming = durable && working;
  const { data: draftData } = useResource((signal) => (streaming ? api.draft(task.id, signal) : Promise.resolve({ text: "" })), {
    key: `d${task.id}-${streaming}`,
    every: streaming ? 1000 : 0,
  });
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
          {error?.kind === "failed" && <p className="quiet">{error.message}</p>}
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
          {working && <div className="thinking-line">{(durable && task.progress) || `${durable ? who : "The worker"} is working`}…</div>}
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
              await send(
                { text, at: Date.now(), pictures: sending },
                () => api.message(task.id, text, sending.length ? sending.map((x) => x.data) : undefined),
                (e) => pics.restore(sending, `Not sent: ${e}`),
              );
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
function landed(e: TranscriptEntry, p: { text: string; at: number; pictures: Picture[] }) {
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
  return ts ? shortTime(ts) : null;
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
      title={e.ts ? shortDateTime(e.ts) : undefined}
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
        Conversation compacted{e.ts ? ` · ${shortTime(e.ts)}` : ""}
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


const panes = (t: Task) =>
  [
    { n: 0, label: agentName(t), hint: `Message ${agentName(t)}…` },
    { n: 1, label: "Shell", hint: "Run a command in the task's shell…" },
    { n: 2, label: "Dev server", hint: "Start a dev server, e.g. npm run dev…" },
  ] as const;

function Terminal({ api, task, onNote, onChanged }: { api: Api; task: Task; onNote: (s: string) => void; onChanged: () => void }) {
  const [pane, setPane] = useState(0);
  const send = async (text: string) => {
    try {
      const r =
        pane === 0 ? await api.message(task.id, text) : pane === 1 ? await api.shell(task.id, text) : await api.dev(task.id, text || null);
      onNote(r.message);
      onChanged();
    } catch (e) {
      onNote((e as Error).message);
    }
  };
  return (
    <div className="term">
      <div className="tabs" role="tablist">
        {panes(task).map((p) => (
          <button key={p.n} role="tab" aria-selected={pane === p.n} className={pane === p.n ? "on" : ""} onClick={() => setPane(p.n)}>
            {p.label}
          </button>
        ))}
      </div>
      {task.window ? (
        <>
          <TermView key={`${task.id}-${pane}`} api={api} task={task.id} pane={pane} />
          <ChatInput
            key={pane}
            mono
            placeholder={panes(task)[pane]!.hint}
            onSend={send}
            trailing={
              pane === 2 ? (
                <IconButton label="Stop the dev server" onClick={() => void send("")}>
                  <Stop size={14} />
                </IconButton>
              ) : undefined
            }
          />
        </>
      ) : (
        <p className="quiet closed">This task's window is closed.</p>
      )}
    </div>
  );
}

type TermState =
  | { status: "loading" }
  | { status: "connecting" }
  | { status: "open" }
  | { status: "closed" }
  | { status: "error"; message: string };

function TermView({ api, task, pane }: { api: Api; task: number; pane: number }) {
  const host = useRef<HTMLDivElement>(null);
  const termRef = useRef<{ options: { theme?: { background?: string; foreground?: string; cursor?: string } } } | null>(null);
  const [state, setState] = useState<TermState>({ status: "loading" });
  const [attempt, setAttempt] = useState(0);
  const theme = useResolvedTheme();

  useEffect(() => {
    const el = host.current;
    if (!el) return;
    let live = true;
    let cleanup = () => {};
    setState({ status: "loading" });
    void (async () => {
      const { init, Terminal: Ghostty, FitAddon } = await import("ghostty-web");
      await init();
      if (!live) return;
      const css = getComputedStyle(el.parentElement!);
      const term = new Ghostty({
        fontSize: 12.5,
        fontFamily: css.getPropertyValue("--mono").trim() || "ui-monospace, Menlo, monospace",
        cursorBlink: false,
        cursorStyle: "bar",
        scrollback: 20000,
        theme: { background: css.backgroundColor, foreground: css.color, cursor: css.color },
      });
      termRef.current = term;
      const fit = new FitAddon();
      term.loadAddon(fit);
      term.open(el);
      fit.fit();
      setState({ status: "connecting" });
      const conn = api.termConn(task, pane);
      const size = () => conn.send({ t: "resize", cols: term.cols, rows: term.rows });
      conn.onState((open) => {
        if (!live) return;
        if (open) {
          setState({ status: "open" });
          size();
        } else {
          setState((s) => (s.status === "error" ? s : { status: "closed" }));
        }
      });
      conn.onError?.(() => {
        if (!live) return;
        setState({ status: "error", message: "Terminal connection failed." });
      });
      conn.onMessage((m) => {
        if (!live) return;
        if (m.t === "error") return setState({ status: "error", message: m.error });
        if (m.t === "out") return term.write(m.data);
        term.write("\x1bc" + m.vt);
      });
      term.onData((data) => conn.send({ t: "input", data }));
      let wheel = 0;
      term.attachCustomWheelEventHandler((e) => {
        if (!term.wasmTerm?.isAlternateScreen()) return false;
        if (!term.hasMouseTracking()) return true;
        const box = el.getBoundingClientRect();
        const col = Math.min(term.cols, Math.max(1, Math.floor(((e.clientX - box.left) / box.width) * term.cols) + 1));
        const row = Math.min(term.rows, Math.max(1, Math.floor(((e.clientY - box.top) / box.height) * term.rows) + 1));
        wheel += e.deltaMode === WheelEvent.DOM_DELTA_LINE ? e.deltaY : e.deltaY / (box.height / term.rows);
        const steps = Math.trunc(wheel);
        wheel -= steps;
        const button = steps < 0 ? 64 : 65;
        const one = term.getMode(1006) ? `\x1b[<${button};${col};${row}M` : `\x1b[M${String.fromCharCode(32 + button, 32 + col, 32 + row)}`;
        if (steps) conn.send({ t: "input", data: one.repeat(Math.min(Math.abs(steps), 10)) });
        return true;
      });
      const resized = term.onResize(size);
      const ro = new ResizeObserver(() => fit.fit());
      ro.observe(el);
      cleanup = () => {
        termRef.current = null;
        ro.disconnect();
        resized.dispose();
        conn.close();
        term.dispose();
      };
    })().catch((e: unknown) => {
      if (live) setState({ status: "error", message: toLoadError(e).message });
    });
    return () => {
      live = false;
      cleanup();
    };
  }, [api, task, pane, attempt]);

  // Re-apply computed theme colours when dark/light theme flips.
  useEffect(() => {
    const el = host.current?.parentElement;
    const term = termRef.current;
    if (!el || !term) return;
    const css = getComputedStyle(el);
    term.options.theme = { background: css.backgroundColor, foreground: css.color, cursor: css.color };
  }, [theme]);

  return (
    <div className="term-view">
      <div className="term-host" ref={host} />
      {(state.status === "loading" || state.status === "connecting") && (
        <div className="term-banner" role="status">
          <span>{state.status === "loading" ? "Loading terminal…" : "Connecting…"}</span>
        </div>
      )}
      {(state.status === "closed" || state.status === "error") && (
        <div className={`term-banner ${state.status === "error" ? "error" : ""}`} role="alert">
          <span>{state.status === "error" ? state.message : "Disconnected"}</span>
          <span className="grow" />
          <Button variant="secondary" className="small" onClick={() => setAttempt((n) => n + 1)}>
            Reconnect
          </Button>
        </div>
      )}
    </div>
  );
}

const EVENT_WORD: Record<string, string> = { status: "Status", progress: "Progress", steer: "You / neo", message: "Note" };

function Activity({ api, task }: { api: Api; task: Task }) {
  const active = !!task.window || !isFinished(task.status);
  const { data, error } = useResource((signal) => api.task(task.id, signal), { key: `a${task.id}`, every: active ? 3000 : 0 });
  const events = data?.events ?? [];
  return (
    <div className="convo">
      <StickyScroll watch={events.length} className="convo-scroll">
        <div className="thread">
          {!data && !error && <p className="quiet">Loading…</p>}
          {error?.kind === "failed" && <p className="quiet">{error.message}</p>}
          {task.context && (
            <div className="comment">
              <div className="comment-who">Context from the chat</div>
              <div className="comment-body">{task.context}</div>
            </div>
          )}
          {events.length > 0 && (
            <ol className="events">
              {events.map((e) => (
                <li key={e.id}>
                  <span className="ev-dot" />
                  <span className="ev-text">
                    <b>{EVENT_WORD[e.kind] ?? e.kind}</b> {e.kind === "status" ? (STATUS_WORD[e.text as Status] ?? e.text) : e.text}
                    <span className="ev-ts"> · {shortTime(e.ts)}</span>
                  </span>
                </li>
              ))}
            </ol>
          )}
          {data && !events.length && !task.context && !task.result && !task.error && <p className="quiet">No activity yet.</p>}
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
