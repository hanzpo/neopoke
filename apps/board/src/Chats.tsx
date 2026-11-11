import { CaretLeft, MagnifyingGlass, NotePencil } from "@phosphor-icons/react";
import { useMemo, useState } from "react";
import type { Api, Task } from "./api.ts";
import { TaskPanel } from "./TaskPanel.tsx";
import { toLoadError } from "./hooks.ts";
import { ago, ChatInput, IconButton, isFinished, Resizer, StatusIcon } from "./ui.tsx";

const day = (iso: string | null) => {
  if (!iso) return "Older";
  const d = new Date(iso);
  const now = new Date();
  const days = Math.floor((new Date(now.toDateString()).getTime() - new Date(d.toDateString()).getTime()) / 86400_000);
  return days <= 0 ? "Today" : days === 1 ? "Yesterday" : days < 7 ? "Previous 7 days" : days < 30 ? "Previous 30 days" : "Older";
};

/** The agents as conversations, the way a chat app lays them out: every task down the
 *  side, newest first, and the open one beside it. */
export function ChatsView({ api, tasks, open, onOpen, onChanged }: { api: Api; tasks: Task[]; open: number | null; onOpen: (id: number | null) => void; onChanged: () => void }) {
  const [q, setQ] = useState("");
  const [composing, setComposing] = useState(false);
  const list = useMemo(() => {
    const s = q.trim().toLowerCase();
    return [...tasks]
      .filter((t) => !s || `${t.title ?? ""} ${t.goal} ${t.result ?? ""}`.toLowerCase().includes(s))
      .sort((a, b) => (b.started_at ?? b.created_at ?? "").localeCompare(a.started_at ?? a.created_at ?? ""));
  }, [tasks, q]);
  const groups = useMemo(() => {
    const out: [string, Task[]][] = [];
    for (const t of list) {
      const g = day(t.started_at ?? t.created_at);
      if (out.at(-1)?.[0] !== g) out.push([g, []]);
      out.at(-1)![1].push(t);
    }
    return out;
  }, [list]);
  const current = tasks.find((t) => t.id === open) ?? null;
  return (
    <div className={`chats ${current || composing ? "has-chat" : ""}`}>
      <aside className="chats-list">
        <Resizer name="chat-list" edge="right" min={220} max={440} />
        <div className="chats-top">
          <label className="chats-search">
            <MagnifyingGlass size={14} />
            <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search chats" />
          </label>
          <IconButton label="New chat" onClick={() => (setComposing(true), onOpen(null))}>
            <NotePencil size={15} />
          </IconButton>
        </div>
        <div className="chats-scroll">
          {groups.map(([g, ts]) => (
            <div key={g}>
              <div className="chats-day">{g}</div>
              {ts.map((t) => (
                <button key={t.id} className={`chats-item ${t.id === open ? "on" : ""}`} onClick={() => (setComposing(false), onOpen(t.id))}>
                  <span className="chats-item-title">{t.title ?? t.goal}</span>
                  <span className="chats-item-meta">
                    {!isFinished(t.status) && <StatusIcon status={t.status} />}
                    {ago(t.finished_at ?? t.started_at ?? t.created_at)}
                  </span>
                </button>
              ))}
            </div>
          ))}
          {!list.length && <p className="list-empty">{q ? "No chats match" : "No chats yet"}</p>}
        </div>
      </aside>
      <div className="chats-main">
        {current ? (
          <TaskPanel key={current.id} api={api} task={current} embedded onClose={() => (setComposing(false), onOpen(null))} onChanged={onChanged} />
        ) : (
          <NewChat api={api} onBack={() => setComposing(false)} onCreated={(t) => (setComposing(false), onChanged(), onOpen(t.id))} />
        )}
      </div>
    </div>
  );
}

function NewChat({ api, onCreated, onBack }: { api: Api; onCreated: (t: Task) => void; onBack: () => void }) {
  const [error, setError] = useState<string | null>(null);
  return (
    <div className="new-chat">
      <IconButton label="Chats" className="new-chat-back" onClick={onBack}>
        <CaretLeft size={16} />
      </IconButton>
      <h2>What should an agent work on?</h2>
      <div className="new-chat-box">
        <ChatInput
          autoFocus
          placeholder="Describe the outcome and what done looks like"
          onSend={(goal) =>
            api.create({ goal, kind: "durable" }).then(
              (t) => (setError(null), onCreated(t)),
              (e: unknown) => {
                setError(toLoadError(e).message);
                throw e;
              },
            )
          }
        />
        {error && <div className="form-error">{error}</div>}
      </div>
    </div>
  );
}
