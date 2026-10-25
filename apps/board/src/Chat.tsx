import {
  Bell,
  BellSlash,
  Briefcase,
  CaretLeft,
  CaretRight,
  ChatsCircle,
  Flower,
  GraduationCap,
  Hash,
  Tray,
  WarningOctagon,
} from "@phosphor-icons/react";
import { Fragment, useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import type { Api, Channel, ChatTurn } from "./api.ts";
import { Lightbox, Pictures, usePictures, type Picture } from "./pictures.tsx";
import { ChatInput, IconButton, Md, StickyScroll, useIndicator, usePoll } from "./ui.tsx";

const ICONS: Record<string, (size: number) => ReactNode> = {
  main: (s) => <span className="monogram" style={{ fontSize: s * 1.05 }}>n</span>,
  swejobs: (s) => <Briefcase size={s} weight="fill" />,
  inbox: (s) => <Tray size={s} weight="fill" />,
  school: (s) => <GraduationCap size={s} weight="fill" />,
  cycle: (s) => <Flower size={s} weight="fill" />,
  errors: (s) => <WarningOctagon size={s} weight="fill" />,
};
const icon = (kind: string, size = 16) => (ICONS[kind] ?? ((s: number) => <Hash size={s} weight="bold" />))(size);

const CHANNEL_KEY = "agents-channel";

/** Recipes post as "[recipe:swejobs] …"; the channel already says where it came from. */
const plain = (text: string) => text.replace(/^\[(recipe:[^\]]+|from the board|system)\]\s*/i, "");

const at = (iso: string) => new Date(iso.endsWith("Z") ? iso : `${iso}Z`);
const clock = (d: Date) => d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
const sameDay = (a: Date, b: Date) => a.toDateString() === b.toDateString();
const yesterday = (d: Date) => sameDay(d, new Date(Date.now() - 86_400_000));

/** Messages' list times: "3:42 PM" today, "Yesterday", a weekday this week, else a date. */
function short(iso: string): string {
  const d = at(iso);
  if (sameDay(d, new Date())) return clock(d);
  if (yesterday(d)) return "Yesterday";
  if (Date.now() - d.getTime() < 6 * 86_400_000) return d.toLocaleDateString([], { weekday: "long" });
  return d.toLocaleDateString([], { month: "numeric", day: "numeric", year: "2-digit" });
}

/** Bursts further apart than this get their own centred timestamp, as in Messages. */
export const GAP = 15 * 60_000;

/** The centred line above a burst: the day in bold, then the time. */
export function stamp(d: Date): ReactNode {
  const day = sameDay(d, new Date())
    ? "Today"
    : yesterday(d)
      ? "Yesterday"
      : Date.now() - d.getTime() < 6 * 86_400_000
        ? d.toLocaleDateString([], { weekday: "long" })
        : d.toLocaleDateString([], { weekday: "short", month: "short", day: "numeric" });
  return (
    <>
      <b>{day}</b> {clock(d)}
    </>
  );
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
                  <CaretRight size={13} weight="bold" className="channel-chevron" aria-hidden />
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

type Line = {
  key: string;
  mine: boolean;
  /** who sent it, for grouping: "you", "neo", or "system" (the channel's own posts) */
  who: string;
  text: string;
  images?: string[];
  local?: Picture[];
  ts?: string;
  pending?: boolean;
  enter?: boolean;
};

/** The timestamp above a message, when it starts a new burst. */
function stampAbove(l: Line, prev?: Line): ReactNode {
  if (!l.ts) return null;
  if (prev && !prev.ts) return null;
  if (prev?.ts && at(l.ts).getTime() - at(prev.ts).getTime() < GAP) return null;
  return stamp(at(l.ts));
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
  const pics = usePictures();
  const [viewing, setViewing] = useState<string | null>(null);
  const closeViewer = useCallback(() => setViewing(null), []);
  // The poll brings only the newest page. Keep every turn seen, so older pages loaded on the
  // way up and turns that slid out of that page stay put.
  const kept = useRef(new Map<number, ChatTurn>());
  for (const t of data?.turns ?? []) kept.current.set(t.id, t);
  const turns = [...kept.current.values()].sort((a, b) => a.id - b.id);
  const [older, setOlder] = useState<{ loading: boolean; more?: boolean }>({ loading: false });
  const loading = useRef(false);
  const more = older.more ?? !!data?.more;
  const loadOlder = () => {
    if (loading.current || !more || !turns.length) return;
    loading.current = true;
    setOlder((o) => ({ ...o, loading: true }));
    api.chat(room, turns[0]!.id).then(
      (v) => {
        for (const t of v.turns) kept.current.set(t.id, t);
        loading.current = false;
        setOlder({ loading: false, more: !!v.more });
      },
      () => {
        loading.current = false;
        setOlder((o) => ({ ...o, loading: false }));
      },
    );
  };
  const lastId = turns.at(-1)?.id ?? 0;
  const mine = turns.findLast((t) => t.role === "user")?.id ?? 0;
  // A sent message shows at once and drops out once the daemon has recorded it.
  const shown = pending.filter((p) => mine <= p.after);
  const busy = !!data?.busy || shown.length > 0;
  // Only messages that arrive while the chat is open animate in, not the history on load.
  // Your own land as the pending bubble did, so only neo's get the entrance.
  const seen = useRef<number | null>(null);
  if (data && seen.current === null) seen.current = lastId;
  const fresh = (id: number, role: string) => seen.current !== null && id > seen.current && role !== "user";
  const main = kind === "main";
  const lines: Line[] = [
    ...turns.map((t) => ({
      key: `t${t.id}`,
      mine: t.role === "user",
      who: t.role === "user" ? "you" : t.role === "system" && !main ? "system" : "neo",
      text: t.text,
      images: t.images,
      ts: t.ts,
      enter: fresh(t.id, t.role),
    })),
    ...shown.map((p, i) => ({ key: `p${i}`, mine: true, who: "you", text: p.text, local: p.pictures, pending: true, enter: true })),
  ];
  const lastMine = lines.findLastIndex((l) => l.mine);

  return (
    <div className={`conversation ${pics.dragging ? "dragging" : ""}`} {...pics.drop}>
      {onBack && (
        <header className="conversation-head">
          <IconButton label="Channels" className="mobile-only conversation-back" onClick={onBack}>
            <CaretLeft size={20} weight="bold" />
          </IconButton>
          <span className={`conversation-who ${busy ? "busy" : ""}`}>
            <span className={`channel-icon k-${kind}`}>{icon(kind, 15)}</span>
            <span className="conversation-name">
              {name}
              <CaretRight size={10} weight="bold" aria-hidden />
            </span>
          </span>
          {onMute && (
            <IconButton label={muted ? "Unmute" : "Mute notifications"} className="small conversation-mute" onClick={onMute}>
              {muted ? <BellSlash size={16} /> : <Bell size={16} />}
            </IconButton>
          )}
        </header>
      )}
      <StickyScroll watch={`${lastId}-${shown.length}-${busy}`} head={turns[0]?.id} onTop={loadOlder} className="chat-scroll">
        {!data && !error && <p className="quiet">Loading the conversation…</p>}
        {older.loading && <p className="quiet chat-older">Loading earlier messages…</p>}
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
        {lines.map((l, i) => {
          const prev = lines[i - 1];
          const next = lines[i + 1];
          const top = stampAbove(l, prev);
          const starts = !!top || prev?.who !== l.who;
          const ends = !next || next.who !== l.who || !!stampAbove(next, l);
          // neo's last bubble hands its tail to the typing bubble below it.
          const tail = ends && !(!l.mine && busy && !next);
          return (
            <Fragment key={l.key}>
              {top && <div className="chat-stamp">{top}</div>}
              {starts && !l.mine && !main && <div className="chat-sender">{l.who === "system" ? name : "neo"}</div>}
              <div
                className={`bubble ${l.mine ? "from-you" : "from-neo"} ${starts ? "start" : ""} ${tail ? "tail" : ""} ${l.pending ? "pending" : ""} ${l.enter ? "enter" : ""}`}
              >
                {l.local ? <Pictures api={api} local={l.local} onOpen={setViewing} /> : <Pictures api={api} ids={l.images} onOpen={setViewing} />}
                {(l.text || !(l.images?.length || l.local?.length)) && (
                  <div className="say-text" title={l.ts ? at(l.ts).toLocaleString() : undefined}>
                    {/* Recipe posts break lines with single newlines, which markdown would join. */}
                    {l.mine ? l.text : <Md>{l.who === "system" ? plain(l.text).replace(/\n(?!\n)/g, "  \n") : l.text}</Md>}
                  </div>
                )}
              </div>
              {i === lastMine && <div className="chat-receipt">{l.pending ? "Sending…" : "Delivered"}</div>}
            </Fragment>
          );
        })}
        {busy && (
          <div className={`bubble from-neo typing tail enter ${lines.at(-1)?.mine === false ? "" : "start"}`} role="status" aria-label="neo is replying">
            <div className="say-text">
              <span />
              <span />
              <span />
            </div>
          </div>
        )}
      </StickyScroll>
      <div className="chat-compose">
        {pics.problemLine}
        {pics.input}
        <ChatInput
          autoFocus
          placeholder={main ? "Message neo…" : `Message neo in ${name}…`}
          ready={pics.pictures.length > 0}
          onPasteFiles={(files) => void pics.attach(files)}
          above={pics.tray}
          leading={pics.button}
          onSend={async (text) => {
            const sending = pics.take();
            const entry = { text, after: mine, pictures: sending };
            setPending((p) => [...p, entry]);
            await api.say(text, room, sending.length ? sending.map((x) => x.data) : undefined).catch((e: Error) => {
              setPending((p) => p.filter((x) => x !== entry));
              pics.restore(sending, `Not sent: ${e.message}`);
            });
            refresh();
          }}
        />
      </div>
      {viewing && <Lightbox url={viewing} onClose={closeViewer} />}
    </div>
  );
}
