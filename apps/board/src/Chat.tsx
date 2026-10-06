import { ChatsCircle } from "@phosphor-icons/react";
import { useRef, useState } from "react";
import type { Api } from "./api.ts";
import { ChatInput, Md, StickyScroll, usePoll } from "./ui.tsx";

/** Talking to neo, the gatekeeper, from the board. It is the same conversation as the
 *  Matrix room: messages sent here are mirrored there and neo replies in both. */
export function Chat({ api }: { api: Api }) {
  const { data, error, refresh } = usePoll(() => api.chat(), 2500, "chat");
  const [pending, setPending] = useState<{ text: string; after: number }[]>([]);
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
  const day = (iso: string) =>
    new Date(iso.endsWith("Z") ? iso : `${iso}Z`).toLocaleDateString([], { weekday: "short", month: "short", day: "numeric" });
  const time = (iso: string) =>
    new Date(iso.endsWith("Z") ? iso : `${iso}Z`).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });

  return (
    <section className="chat">
      <StickyScroll watch={`${lastId}-${shown.length}-${busy}`} className="chat-scroll">
        {!data && !error && <p className="quiet">Loading the conversation…</p>}
        {error && error !== "auth" && <p className="quiet">{error}</p>}
        {data && !turns.length && !shown.length && (
          <div className="empty-state">
            <ChatsCircle size={28} />
            <p>
              {data.room
                ? "No messages yet. Say something to neo."
                : "Message neo in Matrix once first; the board joins that conversation."}
            </p>
          </div>
        )}
        {turns.map((t, i) => {
          const newDay = i === 0 || day(turns[i - 1]!.ts) !== day(t.ts);
          return (
            <div key={t.id} className="chat-row">
              {newDay && <div className="chat-day">{day(t.ts)}</div>}
              <div className={`bubble ${t.role === "user" ? "from-you" : "from-neo"} ${fresh(t.id, t.role) ? "enter" : ""}`}>
                <div className="say-who">
                  {t.role === "user" ? "You" : "neo"}
                  <span className="say-ts">{time(t.ts)}</span>
                </div>
                <div className="say-text">{t.role === "user" ? t.text : <Md>{t.text}</Md>}</div>
              </div>
            </div>
          );
        })}
        {shown.map((p, i) => (
          <div key={`p${i}`} className="chat-row">
            <div className="bubble from-you pending enter">
              <div className="say-who">You</div>
              <div className="say-text">{p.text}</div>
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
        <ChatInput
          autoFocus
          placeholder="Message neo…"
          onSend={async (text) => {
            setPending((p) => [...p, { text, after: mine }]);
            await api.say(text).catch(() => setPending((p) => p.filter((x) => x.text !== text)));
            refresh();
          }}
        />
      </div>
    </section>
  );
}
