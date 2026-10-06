import { Bell, BellSlash, Briefcase, CaretLeft, ChatCircleDots, ChatsCircle, GraduationCap, Hash, ImageSquare, Tray } from "@phosphor-icons/react";
import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import type { Api, Channel } from "./api.ts";
import { ChatPicture, imageFiles, Lightbox, MAX_PICTURES, prepare, Tray as PictureTray, type Picture } from "./pictures.tsx";
import { ChatInput, IconButton, Md, StickyScroll, useIndicator, usePoll } from "./ui.tsx";

const ICONS: Record<string, (size: number) => ReactNode> = {
  main: (s) => <ChatCircleDots size={s} weight="fill" />,
  swejobs: (s) => <Briefcase size={s} weight="fill" />,
  inbox: (s) => <Tray size={s} weight="fill" />,
  school: (s) => <GraduationCap size={s} weight="fill" />,
};
const icon = (kind: string, size = 16) => (ICONS[kind] ?? ((s: number) => <Hash size={s} weight="bold" />))(size);

const CHANNEL_KEY = "agents-channel";

/** Recipes post as "[recipe:swejobs] …"; the channel already says where it came from. */
const plain = (text: string) => text.replace(/^\[(recipe:[^\]]+|from the board|system)\]\s*/i, "");

/** "3:42 PM" today, "Mon" this week, "Oct 2" before that: list times, Slack-style. */
function short(iso: string): string {
  const d = new Date(iso.endsWith("Z") ? iso : `${iso}Z`);
  const days = (Date.now() - d.getTime()) / 86_400_000;
  if (d.toDateString() === new Date().toDateString()) return d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
  if (days < 6) return d.toLocaleDateString([], { weekday: "short" });
  return d.toLocaleDateString([], { month: "short", day: "numeric" });
}

function initialChannel(): string {
  const fromUrl = new URLSearchParams(location.search).get("channel");
  if (fromUrl) return fromUrl;
  try {
    return localStorage.getItem(CHANNEL_KEY) ?? "main";
  } catch {
    return "main";
  }
}

/** Channels: neo itself plus a room per recipe feed (SWE jobs, Inbox, School), each its own
 *  conversation with neo. A list beside the conversation on a desktop; on a phone, the list
 *  first and a tap into one, like Messages. */
export function Chat({ api }: { api: Api }) {
  const { data: channels, error, refresh } = usePoll(() => api.channels(), 5000, "channels");
  const [kind, setKind] = useState(initialChannel);
  // Phones show one pane at a time; a channel named in the URL opens straight into it.
  const [open, setOpen] = useState(() => new URLSearchParams(location.search).has("channel"));
  const [muted, setMuted] = useState<Record<string, boolean>>({});
  const list = useIndicator<HTMLDivElement>(`${kind}-${channels?.length}`);

  useEffect(() => {
    try {
      localStorage.setItem(CHANNEL_KEY, kind);
    } catch {}
    const u = new URL(location.href);
    u.searchParams.set("channel", kind);
    history.replaceState(history.state, "", u);
  }, [kind]);

  // An older daemon without channels: just the one conversation, as before.
  if (error && error !== "auth" && !channels) return <Conversation api={api} name="neo" kind="main" />;

  const all = channels ?? [];
  const current = all.find((c) => c.kind === kind) ?? all[0];
  const isMuted = (c: Channel) => muted[c.id] ?? c.muted;
  const toggleMute = (c: Channel) => {
    const next = !isMuted(c);
    setMuted((m) => ({ ...m, [c.id]: next }));
    void api.mute(c.id, next).then(refresh, () => setMuted((m) => ({ ...m, [c.id]: !next })));
  };
  const choose = (c: Channel) => {
    setKind(c.kind);
    setOpen(true);
  };

  return (
    <section className={`chats ${open ? "open" : ""}`}>
      <div className="channel-list has-ind" role="listbox" aria-label="Channels" ref={list}>
        {!channels && <p className="quiet">Loading channels…</p>}
        {all.map((c) => (
          <div
            key={c.id}
            className={`channel ${c === current ? "on" : ""} ${isMuted(c) ? "muted" : ""}`}
            role="option"
            aria-selected={c === current}
            onContextMenu={(e) => (e.preventDefault(), toggleMute(c))}
          >
            <button className="channel-open" onClick={() => choose(c)}>
              <span className={`channel-icon k-${c.kind}`}>{icon(c.kind)}</span>
              <span className="channel-text">
                <span className="channel-top">
                  <span className="channel-name">{c.name}</span>
                  {isMuted(c) && <BellSlash size={12} className="channel-muted" aria-label="Muted" />}
                  {c.last && <span className="channel-time">{short(c.last.ts)}</span>}
                </span>
                <span className="channel-preview">
                  {c.busy ? (
                    <span className="dots" aria-label="neo is replying">
                      <span />
                      <span />
                      <span />
                    </span>
                  ) : c.last ? (
                    `${c.last.role === "user" ? "You: " : ""}${plain(c.last.text).replace(/\*\*/g, "").replace(/\s+/g, " ")}`
                  ) : (
                    "No messages yet"
                  )}
                </span>
              </span>
            </button>
            <IconButton label={isMuted(c) ? "Unmute" : "Mute notifications"} className="channel-mute small" onClick={() => toggleMute(c)}>
              {isMuted(c) ? <Bell size={14} /> : <BellSlash size={14} />}
            </IconButton>
          </div>
        ))}
      </div>
      {current ? (
        <Conversation
          key={current.id}
          api={api}
          room={current.id}
          name={current.name}
          kind={current.kind}
          muted={isMuted(current)}
          onMute={() => toggleMute(current)}
          onBack={() => setOpen(false)}
        />
      ) : (
        <div className="conversation" />
      )}
    </section>
  );
}

/** One channel's conversation. It is the same conversation as its Matrix room: messages
 *  sent here are mirrored there and neo replies in both. */
function Conversation({
  api,
  room,
  name,
  kind,
  muted,
  onMute,
  onBack,
}: {
  api: Api;
  room?: string;
  name: string;
  kind: string;
  muted?: boolean;
  onMute?: () => void;
  onBack?: () => void;
}) {
  const { data, error, refresh } = usePoll(() => api.chat(room), 2500, `chat-${room ?? "main"}`);
  const [pending, setPending] = useState<{ text: string; after: number; pictures: Picture[] }[]>([]);
  const [pictures, setPictures] = useState<Picture[]>([]);
  const [problem, setProblem] = useState<string | null>(null);
  const [dragging, setDragging] = useState(false);
  const [viewing, setViewing] = useState<string | null>(null);
  const closeViewer = useCallback(() => setViewing(null), []);
  const picker = useRef<HTMLInputElement>(null);
  const attach = async (files: File[]) => {
    setProblem(null);
    const room = MAX_PICTURES - pictures.length;
    if (files.length > room) setProblem(`Up to ${MAX_PICTURES} pictures per message.`);
    const ready = await Promise.allSettled(files.slice(0, Math.max(0, room)).map(prepare));
    const bad = ready.find((r) => r.status === "rejected");
    if (bad) setProblem((bad as PromiseRejectedResult).reason.message);
    setPictures((p) => [...p, ...ready.flatMap((r) => (r.status === "fulfilled" ? [r.value] : []))].slice(0, MAX_PICTURES));
  };
  const turns = data?.turns ?? [];
  const lastId = turns.at(-1)?.id ?? 0;
  const mine = turns.filter((t) => t.role === "user").length;
  // A sent message shows at once and drops out once the daemon has recorded it.
  const shown = pending.filter((p) => mine <= p.after);
  const busy = !!data?.busy || shown.length > 0;
  // Only messages that arrive while the chat is open animate in, not the history on load.
  // Your own land as the pending bubble did, so only neo's get the entrance.
  const seen = useRef<number | null>(null);
  if (data && seen.current === null) seen.current = lastId;
  const fresh = (id: number, role: string) => seen.current !== null && id > seen.current && role !== "user";
  const main = kind === "main";
  const day = (iso: string) =>
    new Date(iso.endsWith("Z") ? iso : `${iso}Z`).toLocaleDateString([], { weekday: "short", month: "short", day: "numeric" });
  const time = (iso: string) =>
    new Date(iso.endsWith("Z") ? iso : `${iso}Z`).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });

  return (
    <div
      className={`conversation ${dragging ? "dragging" : ""}`}
      onDragOver={(e) => {
        if (!e.dataTransfer.types.includes("Files")) return;
        e.preventDefault();
        setDragging(true);
      }}
      onDragLeave={(e) => !e.currentTarget.contains(e.relatedTarget as Node | null) && setDragging(false)}
      onDrop={(e) => {
        if (!e.dataTransfer.types.includes("Files")) return;
        e.preventDefault();
        setDragging(false);
        void attach(imageFiles(e.dataTransfer.files));
      }}
    >
      {onBack && (
        <header className="conversation-head">
          <IconButton label="Channels" className="mobile-only conversation-back" onClick={onBack}>
            <CaretLeft size={20} weight="bold" />
          </IconButton>
          <span className={`channel-icon k-${kind}`}>{icon(kind, 14)}</span>
          <span className="conversation-name">{name}</span>
          {onMute && (
            <IconButton label={muted ? "Unmute" : "Mute notifications"} className="small conversation-mute" onClick={onMute}>
              {muted ? <BellSlash size={16} /> : <Bell size={16} />}
            </IconButton>
          )}
        </header>
      )}
      <StickyScroll watch={`${lastId}-${shown.length}-${busy}`} className="chat-scroll">
        {!data && !error && <p className="quiet">Loading the conversation…</p>}
        {error && error !== "auth" && <p className="quiet">{error}</p>}
        {data && !turns.length && !shown.length && (
          <div className="empty-state">
            <ChatsCircle size={28} />
            <p>
              {!data.room
                ? "Message neo in Matrix once first; the board joins that conversation."
                : main
                  ? "No messages yet. Say something to neo."
                  : `Nothing in ${name} yet. Posts land here, and neo answers here with this channel's context.`}
            </p>
          </div>
        )}
        {turns.map((t, i) => {
          const newDay = i === 0 || day(turns[i - 1]!.ts) !== day(t.ts);
          const you = t.role === "user";
          return (
            <div key={t.id} className="chat-row">
              {newDay && <div className="chat-day">{day(t.ts)}</div>}
              <div className={`bubble ${you ? "from-you" : "from-neo"} ${fresh(t.id, t.role) ? "enter" : ""}`}>
                <div className="say-who">
                  {you ? "You" : t.role === "system" && !main ? name : "neo"}
                  <span className="say-ts">{time(t.ts)}</span>
                </div>
                {!!t.images?.length && (
                  <div className="pics">
                    {t.images.map((id) => (
                      <ChatPicture key={id} api={api} id={id} onOpen={setViewing} />
                    ))}
                  </div>
                )}
                {(t.text || !t.images?.length) && (
                  <div className="say-text">
                    {/* Recipe posts break lines with single newlines, which markdown would join. */}
                    {you ? t.text : <Md>{t.role === "system" ? plain(t.text).replace(/\n(?!\n)/g, "  \n") : t.text}</Md>}
                  </div>
                )}
              </div>
            </div>
          );
        })}
        {shown.map((p, i) => (
          <div key={`p${i}`} className="chat-row">
            <div className="bubble from-you pending enter">
              <div className="say-who">You</div>
              {!!p.pictures.length && (
                <div className="pics">
                  {p.pictures.map((x) => (
                    <span key={x.preview} className="pic">
                      <img src={x.preview} alt="" />
                    </span>
                  ))}
                </div>
              )}
              {p.text && <div className="say-text">{p.text}</div>}
            </div>
          </div>
        ))}
        {busy && (
          <div className="chat-row">
            <div className="bubble from-neo typing enter" role="status" aria-label="neo is replying">
              <div className="say-text">
                <span />
                <span />
                <span />
              </div>
            </div>
          </div>
        )}
      </StickyScroll>
      <div className="chat-compose">
        {problem && (
          <p className="compose-problem" role="alert">
            {problem}
          </p>
        )}
        <input
          ref={picker}
          type="file"
          accept="image/*"
          multiple
          hidden
          onChange={(e) => {
            void attach(imageFiles(e.target.files));
            e.target.value = "";
          }}
        />
        <ChatInput
          autoFocus
          placeholder={main ? "Message neo…" : `Message neo in ${name}…`}
          ready={pictures.length > 0}
          onPasteFiles={(files) => void attach(files)}
          above={pictures.length ? <PictureTray pictures={pictures} onRemove={(i) => setPictures((p) => p.filter((_, j) => j !== i))} /> : undefined}
          leading={
            <IconButton label="Attach pictures" className="attach" disabled={pictures.length >= MAX_PICTURES} onClick={() => picker.current?.click()}>
              <ImageSquare size={18} />
            </IconButton>
          }
          onSend={async (text) => {
            const sending = pictures;
            const entry = { text, after: mine, pictures: sending };
            setPictures([]);
            setProblem(null);
            setPending((p) => [...p, entry]);
            await api.say(text, room, sending.length ? sending.map((x) => x.data) : undefined).catch((e: Error) => {
              setPending((p) => p.filter((x) => x !== entry));
              setPictures(sending);
              setProblem(`Not sent: ${e.message}`);
            });
            refresh();
          }}
        />
      </div>
      {viewing && <Lightbox url={viewing} onClose={closeViewer} />}
    </div>
  );
}
