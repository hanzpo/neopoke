import {
  Bell,
  BellSlash,
  Briefcase,
  CaretLeft,
  Flower,
  GraduationCap,
  Hash,
  Tray,
  WarningOctagon,
} from "@phosphor-icons/react";
import { Fragment, useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import type { Api, Channel, ChatTurn } from "./api.ts";
import { Lightbox, Pictures, usePictures, type Picture } from "./pictures.tsx";
import mark from "./logo-mark.svg";
import { ChatInput, IconButton, Md, StickyScroll, Who, Resizer } from "./ui.tsx";
import { usePending, useResource } from "./hooks.ts";

const ICONS: Record<string, (size: number) => ReactNode> = {
  main: () => <img src={mark} alt="" className="channel-mark" />,
  swejobs: (s) => <Briefcase size={s} weight="fill" />,
  inbox: (s) => <Tray size={s} weight="fill" />,
  school: (s) => <GraduationCap size={s} weight="fill" />,
  cycle: (s) => <Flower size={s} weight="fill" />,
  errors: (s) => <WarningOctagon size={s} weight="fill" />,
};
const icon = (kind: string, size = 14) => (ICONS[kind] ?? ((s: number) => <Hash size={s} weight="bold" />))(size);

const CHANNEL_KEY = "agents-channel";

/** Recipes post as "[recipe:swejobs] …"; the channel already says where it came from. */
const plain = (text: string) => text.replace(/^\[(recipe:[^\]]+|from the board|system)\]\s*/i, "");

const at = (iso: string) => new Date(iso.endsWith("Z") ? iso : `${iso}Z`);
const clock = (d: Date) => d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
const sameDay = (a: Date, b: Date) => a.toDateString() === b.toDateString();
const yesterday = (d: Date) => sameDay(d, new Date(Date.now() - 86_400_000));

/** List times: "3:42 PM" today, "Yesterday", a weekday this week, else a date. */
function short(iso: string): string {
  const d = at(iso);
  if (sameDay(d, new Date())) return clock(d);
  if (yesterday(d)) return "Yesterday";
  if (Date.now() - d.getTime() < 6 * 86_400_000) return d.toLocaleDateString([], { weekday: "short" });
  return d.toLocaleDateString([], { month: "short", day: "numeric" });
}

/** Bursts further apart than this get their own timestamp. */
export const GAP = 15 * 60_000;

/** The line above a burst: the day, then the time. */
export function stamp(d: Date): string {
  const day = sameDay(d, new Date())
    ? "Today"
    : yesterday(d)
      ? "Yesterday"
      : Date.now() - d.getTime() < 6 * 86_400_000
        ? d.toLocaleDateString([], { weekday: "long" })
        : d.toLocaleDateString([], { weekday: "short", month: "short", day: "numeric" });
  return `${day}, ${clock(d)}`;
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
 *  first and a tap into one. */
export function Chat({ api, extra }: { api: Api; extra?: ReactNode }) {
  const { data: channels, error, refresh } = useResource(() => api.channels(), { key: "channels", every: 5000 });
  const [kind, setKind] = useState(initialChannel);
  // Phones show one pane at a time; a channel named in the URL opens straight into it.
  const [open, setOpen] = useState(() => new URLSearchParams(location.search).has("channel"));
  const [muted, setMuted] = useState<Record<string, boolean>>({});

  useEffect(() => {
    try {
      localStorage.setItem(CHANNEL_KEY, kind);
    } catch {}
    const u = new URL(location.href);
    u.searchParams.set("channel", kind);
    history.replaceState(history.state, "", u);
  }, [kind]);

  // An older daemon without channels: just the one conversation, as before.
  if (error?.kind === "failed" && !channels)
    return (
      <section className="inbox solo open">
        <Conversation api={api} name="neo" kind="main" />
      </section>
    );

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
    <section className={`inbox ${open ? "open" : ""}`}>
      <div className="inbox-list">
        <Resizer name="chats" edge="right" min={240} max={520} />
        <header className="view-head">
          <h1 className="view-title">Chat</h1>
          <span className="grow" />
          {extra}
        </header>
        <div className="channels" role="listbox" aria-label="Channels">
          {all.map((c) => (
            <div
              key={c.id}
              className={`channel ${c === current ? "on" : ""} ${isMuted(c) ? "muted" : ""}`}
              role="option"
              aria-selected={c === current}
              onContextMenu={(e) => (e.preventDefault(), toggleMute(c))}
            >
              <button className="channel-open" onClick={() => choose(c)}>
                <span className={`channel-icon k-${c.kind}`}>{icon(c.kind, 16)}</span>
                <span className="channel-text">
                  <span className="channel-top">
                    <span className="channel-name">{c.name}</span>
                    {isMuted(c) && <BellSlash size={12} className="channel-muted" aria-label="Muted" />}
                  </span>
                  <span className="channel-bottom">
                    <span className="channel-preview">
                      {c.busy
                        ? "Thinking…"
                        : c.last
                          ? `${c.last.role === "user" ? "You: " : ""}${plain(c.last.text).replace(/\*\*/g, "").replace(/\s+/g, " ")}`
                          : ""}
                    </span>
                    {c.last && <span className="channel-time">{short(c.last.ts)}</span>}
                  </span>
                </span>
              </button>
              <IconButton label={isMuted(c) ? "Unmute" : "Mute notifications"} className="channel-mute small" onClick={() => toggleMute(c)}>
                {isMuted(c) ? <Bell size={13} /> : <BellSlash size={13} />}
              </IconButton>
            </div>
          ))}
        </div>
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
};

/** The timestamp above a message, when it starts a new burst. */
function stampAbove(l: Line, prev?: Line): string | null {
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
  const { data, error, refresh } = useResource(() => api.chat(room), { key: `chat-${room ?? "main"}`, every: 2500 });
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
  const { shown, send } = usePending<{ text: string; after: number; pictures: Picture[] }, ChatTurn>(
    `chat-${room ?? "main"}`,
    turns,
    (t, p) => t.role === "user" && t.id > p.after,
  );
  const busy = !!data?.busy || shown.length > 0;
  const main = kind === "main";
  const lines: Line[] = [
    ...turns.map((t) => ({
      key: `t${t.id}`,
      mine: t.role === "user",
      who: t.role === "user" ? "you" : t.role === "system" && !main ? "system" : "neo",
      text: t.text,
      images: t.images,
      ts: t.ts,
    })),
    ...shown.map((p, i) => ({ key: `p${i}`, mine: true, who: "you", text: p.text, local: p.pictures, pending: true })),
  ];

  return (
    <div className={`conversation ${pics.dragging ? "dragging" : ""}`} {...pics.drop}>
      {onBack && (
        <header className="view-head">
          <IconButton label="Channels" className="mobile-only" onClick={onBack}>
            <CaretLeft size={16} />
          </IconButton>
          <span className={`channel-icon small k-${kind}`}>{icon(kind, 12)}</span>
          <span className="view-title">{name}</span>
          <span className="grow" />
          {onMute && (
            <IconButton label={muted ? "Unmute" : "Mute notifications"} onClick={onMute}>
              {muted ? <BellSlash size={15} /> : <Bell size={15} />}
            </IconButton>
          )}
        </header>
      )}
      <StickyScroll watch={`${lastId}-${shown.length}-${busy}`} head={turns[0]?.id} onTop={loadOlder} className="convo-scroll">
        <div className="thread">
          {!data && !error && <p className="quiet">Loading…</p>}
          {older.loading && <p className="quiet">Loading earlier messages…</p>}
          {error?.kind === "failed" && <p className="quiet">{error.message}</p>}
          {data && !data.room && !turns.length && !shown.length && (
            <p className="quiet">Message neo in Matrix once first; the board joins that conversation.</p>
          )}
          {lines.map((l, i) => {
            const prev = lines[i - 1];
            const top = stampAbove(l, prev);
            const starts = !!top || prev?.who !== l.who;
            return (
              <Fragment key={l.key}>
                {top && <div className="stamp">{top}</div>}
                {starts && !l.mine && (
                  <Who
                    avatar={l.who === "system" ? <span className={`channel-icon tiny k-${kind}`}>{icon(kind, 11)}</span> : <img src={mark} alt="" />}
                    name={l.who === "system" ? name : "neo"}
                    time={l.ts ? clock(at(l.ts)) : null}
                  />
                )}
                <div className={`msg ${l.mine ? "you" : "agent"} ${l.pending ? "pending" : ""}`}>
                  {l.local ? <Pictures api={api} local={l.local} onOpen={setViewing} /> : <Pictures api={api} ids={l.images} onOpen={setViewing} />}
                  {(l.text || !(l.images?.length || l.local?.length)) && (
                    <div className="msg-text" title={l.ts ? at(l.ts).toLocaleString() : undefined}>
                      {/* Recipe posts break lines with single newlines, which markdown would join. */}
                      {l.mine ? l.text : <Md>{l.who === "system" ? plain(l.text).replace(/\n(?!\n)/g, "  \n") : l.text}</Md>}
                    </div>
                  )}
                </div>
              </Fragment>
            );
          })}
          {busy && (
            <div className="thinking-line" role="status">
              Thinking…
            </div>
          )}
        </div>
      </StickyScroll>
      <div className="thread compose">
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
            await send(
              { text, after: mine, pictures: sending },
              () => api.say(text, room, sending.length ? sending.map((x) => x.data) : undefined),
              (e) => pics.restore(sending, `Not sent: ${e}`),
            );
            refresh();
          }}
        />
      </div>
      {viewing && <Lightbox url={viewing} onClose={closeViewer} />}
    </div>
  );
}
