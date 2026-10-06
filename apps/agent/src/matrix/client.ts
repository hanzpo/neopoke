// Minimal Matrix client-server API client. Zero deps, no E2EE.
// Long-polls /sync, sends markdown messages, joins rooms, shows typing.
import { randomUUID } from "node:crypto";

export interface MatrixConfig {
  homeserver: string; // https://matrix.hanzpo.com
  userId: string; // @neopoke:hanzpo.com
  accessToken: string;
  deviceId?: string;
  /** First retry delay; doubles per attempt. Only tests need to change it. */
  retryBaseMs?: number;
}

export interface RoomMessage {
  roomId: string;
  eventId: string;
  sender: string;
  body: string;
  ts: number;
  encrypted: boolean;
  /** pictures sent with it, already stored in the workspace */
  images?: { id: string; mime: string; data: Buffer }[];
  /** an m.image event's picture, still on the homeserver; the daemon fetches it */
  image?: { url: string; mime: string; size?: number };
}

type MessageHandler = (m: RoomMessage) => void | Promise<void>;

export class MatrixClient {
  private hs: string;
  readonly userId: string;
  private token: string;
  private since?: string;
  private retryBaseMs: number;
  private stopped = false;
  private handlers: MessageHandler[] = [];
  private inviteHandlers: ((roomId: string, inviter: string) => void | Promise<void>)[] = [];

  constructor(cfg: MatrixConfig) {
    this.hs = cfg.homeserver.replace(/\/$/, "");
    this.userId = cfg.userId;
    this.token = cfg.accessToken;
    this.retryBaseMs = cfg.retryBaseMs ?? 1000;
  }

  /** Homeserver call with retries. A rate limit, a 5xx or a dropped connection is
   *  temporary and worth waiting out; anything else is a real error and throws. */
  private async api<T>(method: string, path: string, body?: unknown, query?: Record<string, string>): Promise<T> {
    const url = new URL(this.hs + path);
    for (const [k, v] of Object.entries(query ?? {})) url.searchParams.set(k, v);
    let lastError = "";
    for (let attempt = 0; attempt < 5; attempt++) {
      if (attempt) await sleep(Math.min(30_000, this.retryBaseMs * 2 ** (attempt - 1)));
      let res: Response;
      try {
        res = await fetch(url, {
          method,
          headers: { authorization: `Bearer ${this.token}`, ...(body ? { "content-type": "application/json" } : {}) },
          body: body ? JSON.stringify(body) : undefined,
        });
      } catch (err) {
        lastError = (err as Error).message; // unreachable homeserver, DNS, dropped socket
        continue;
      }
      if (res.status === 429) {
        // Matrix says how long to wait; respect it rather than guessing.
        const retry = await res.json().catch(() => ({}) as any);
        await sleep(Math.min(60_000, Number(retry?.retry_after_ms) || 2000));
        lastError = "rate limited";
        continue;
      }
      if (res.status >= 500) {
        lastError = `${res.status}`;
        continue;
      }
      if (!res.ok) {
        const text = await res.text().catch(() => "");
        throw new Error(`matrix ${method} ${path} -> ${res.status}: ${text.slice(0, 300)}`);
      }
      return (await res.json()) as T;
    }
    throw new Error(`matrix ${method} ${path} failed after retries: ${lastError}`);
  }

  onMessage(h: MessageHandler) {
    this.handlers.push(h);
  }
  onInvite(h: (roomId: string, inviter: string) => void | Promise<void>) {
    this.inviteHandlers.push(h);
  }

  async whoami(): Promise<string> {
    const r = await this.api<{ user_id: string }>("GET", "/_matrix/client/v3/account/whoami");
    return r.user_id;
  }

  async joinRoom(roomIdOrAlias: string): Promise<string> {
    const r = await this.api<{ room_id: string }>("POST", `/_matrix/client/v3/join/${encodeURIComponent(roomIdOrAlias)}`);
    return r.room_id;
  }

  async createRoom(opts: { name?: string; invite?: string[]; topic?: string; isDirect?: boolean }): Promise<string> {
    const r = await this.api<{ room_id: string }>("POST", "/_matrix/client/v3/createRoom", {
      name: opts.name,
      topic: opts.topic,
      invite: opts.invite ?? [],
      is_direct: opts.isDirect ?? false,
      preset: "trusted_private_chat",
      // deliberately no m.room.encryption -> stays unencrypted so the bot can read it
    });
    return r.room_id;
  }

  async sendText(roomId: string, text: string): Promise<string> {
    const txn = randomUUID();
    const content: Record<string, unknown> = { msgtype: "m.text", body: text };
    const html = mdToHtml(text);
    content.format = "org.matrix.custom.html";
    content.formatted_body = html;
    const r = await this.api<{ event_id: string }>(
      "PUT",
      `/_matrix/client/v3/rooms/${encodeURIComponent(roomId)}/send/m.room.message/${txn}`,
      content,
    );
    return r.event_id;
  }

  /** Upload bytes to Matrix media storage, then send an image/file event with a caption. */
  async sendMedia(roomId: string, data: Uint8Array, opts: { name: string; mime: string; caption?: string }): Promise<string> {
    const url = new URL(this.hs + "/_matrix/media/v3/upload");
    url.searchParams.set("filename", opts.name);
    const upload = await fetch(url, {
      method: "POST",
      headers: { authorization: `Bearer ${this.token}`, "content-type": opts.mime },
      body: data as BodyInit,
    });
    if (!upload.ok) throw new Error(`matrix media upload -> ${upload.status}: ${(await upload.text()).slice(0, 300)}`);
    const { content_uri } = (await upload.json()) as { content_uri: string };
    const image = opts.mime.startsWith("image/");
    const content: Record<string, unknown> = {
      msgtype: image ? "m.image" : "m.file",
      body: opts.caption || opts.name,
      filename: opts.name,
      url: content_uri,
      info: { mimetype: opts.mime, size: data.byteLength },
    };
    if (opts.caption) content["org.matrix.msc1767.caption"] = opts.caption;
    const r = await this.api<{ event_id: string }>(
      "PUT",
      `/_matrix/client/v3/rooms/${encodeURIComponent(roomId)}/send/m.room.message/${randomUUID()}`,
      content,
    );
    return r.event_id;
  }

  /** Fetch an mxc:// upload, refusing anything over `maxBytes`. Tries the authenticated
   *  media API first; older homeservers only have the legacy one. */
  async download(mxc: string, maxBytes: number): Promise<Buffer> {
    const m = /^mxc:\/\/([^/]+)\/([^/?#]+)$/.exec(mxc);
    if (!m) throw new Error(`not an mxc url: ${mxc}`);
    const path = `${encodeURIComponent(m[1]!)}/${encodeURIComponent(m[2]!)}`;
    let res = await fetch(`${this.hs}/_matrix/client/v1/media/download/${path}`, { headers: { authorization: `Bearer ${this.token}` } });
    if (res.status === 404 || res.status === 400) res = await fetch(`${this.hs}/_matrix/media/v3/download/${path}`);
    if (!res.ok) throw new Error(`matrix media download -> ${res.status}`);
    if (Number(res.headers.get("content-length")) > maxBytes) throw new Error("picture too large");
    const data = Buffer.from(await res.arrayBuffer());
    if (data.length > maxBytes) throw new Error("picture too large");
    return data;
  }

  async setTyping(roomId: string, typing: boolean, timeoutMs = 30_000): Promise<void> {
    try {
      await this.api(
        "PUT",
        `/_matrix/client/v3/rooms/${encodeURIComponent(roomId)}/typing/${encodeURIComponent(this.userId)}`,
        typing ? { typing: true, timeout: timeoutMs } : { typing: false },
      );
    } catch {
      /* typing is best-effort */
    }
  }

  async markRead(roomId: string, eventId: string): Promise<void> {
    try {
      await this.api("POST", `/_matrix/client/v3/rooms/${encodeURIComponent(roomId)}/receipt/m.read/${encodeURIComponent(eventId)}`, {});
    } catch {
      /* best-effort */
    }
  }

  stop() {
    this.stopped = true;
  }

  /** Initial sync to grab a since-token without replaying history, then long-poll.
   *  A homeserver that is down must never take the daemon with it: both the first
   *  sync and the loop back off and keep trying, and only the first failure and the
   *  recovery are logged, so an outage does not fill the log either. */
  async start() {
    let backoffMs = 3000;
    let failing = false;
    const recovered = () => {
      if (failing) console.log("[matrix] sync recovered");
      failing = false;
      backoffMs = 3000;
    };
    const failed = (err: unknown) => {
      if (!failing) console.error("[matrix] sync failing, will keep retrying:", (err as Error).message);
      failing = true;
    };

    while (!this.stopped && this.since === undefined) {
      try {
        const first = await this.api<any>("GET", "/_matrix/client/v3/sync", undefined, { timeout: "0", filter: FILTER });
        this.since = first.next_batch;
        recovered();
        await this.handleInvites(first);
      } catch (err) {
        failed(err);
        await sleep(backoffMs);
        backoffMs = Math.min(60_000, backoffMs * 2);
      }
    }

    while (!this.stopped) {
      let data: any;
      try {
        data = await this.api<any>("GET", "/_matrix/client/v3/sync", undefined, { since: this.since!, timeout: "30000", filter: FILTER });
        recovered();
      } catch (err) {
        failed(err);
        await sleep(backoffMs);
        backoffMs = Math.min(60_000, backoffMs * 2);
        continue;
      }
      this.since = data.next_batch;
      await this.handleInvites(data);
      await this.handleJoined(data);
    }
  }

  private async handleInvites(data: any) {
    const invites = data.rooms?.invite ?? {};
    for (const [roomId, room] of Object.entries<any>(invites)) {
      const ev = (room.invite_state?.events ?? []).find((e: any) => e.type === "m.room.member" && e.state_key === this.userId);
      const inviter = ev?.sender ?? "unknown";
      for (const h of this.inviteHandlers) await h(roomId, inviter);
    }
  }

  private async handleJoined(data: any) {
    const joined = data.rooms?.join ?? {};
    for (const [roomId, room] of Object.entries<any>(joined)) {
      const events = room.timeline?.events ?? [];
      const encrypted = events.some((e: any) => e.type === "m.room.encrypted");
      for (const e of events) {
        if (e.type !== "m.room.message") continue;
        if (e.sender === this.userId) continue;
        const type = e.content?.msgtype;
        if (type !== "m.text" && type !== "m.notice" && type !== "m.image") continue;
        const image = type === "m.image" && typeof e.content?.url === "string" ? e.content.url : undefined;
        if (type === "m.image" && !image) continue;
        const msg: RoomMessage = {
          roomId,
          eventId: e.event_id,
          sender: e.sender,
          body: type === "m.image" ? imageCaption(e.content) : String(e.content?.body ?? ""),
          ts: e.origin_server_ts ?? Date.now(),
          encrypted,
          ...(image ? { image: { url: image, mime: String(e.content?.info?.mimetype ?? ""), size: Number(e.content?.info?.size) || undefined } } : {}),
        };
        for (const h of this.handlers) await h(msg);
      }
    }
  }
}

/** An image's `body` is its caption only when a separate `filename` says what the file is
 *  called (MSC2530); otherwise it is just the file name. */
export function imageCaption(content: any): string {
  const body = String(content?.body ?? "");
  return content?.filename && content.filename !== body ? body : "";
}

// Only sync room messages/members; skip presence, typing, account data noise.
const FILTER = JSON.stringify({
  room: {
    timeline: { limit: 20, types: ["m.room.message", "m.room.encrypted"] },
    state: { types: ["m.room.member", "m.room.encryption"] },
  },
  presence: { types: [] },
  account_data: { types: [] },
});

function sleep(ms: number) {
  return new Promise((r) => setTimeout(r, ms));
}

function escapeHtml(s: string): string {
  return s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

const FENCE = ""; // private-use sentinel for extracted code fences

/** Tiny markdown -> HTML for Matrix formatted_body (code, bold, italic, inline code, links). */
export function mdToHtml(md: string): string {
  const fences: string[] = [];
  let s = md.replace(/```(\w*)\n?([\s\S]*?)```/g, (_m, lang, code) => {
    fences.push(`<pre><code${lang ? ` class="language-${lang}"` : ""}>${escapeHtml(String(code).replace(/\n$/, ""))}</code></pre>`);
    return `${FENCE}${fences.length - 1}${FENCE}`;
  });
  s = escapeHtml(s);
  s = s.replace(/`([^`]+)`/g, (_m, c) => `<code>${c}</code>`);
  s = s.replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
  s = s.replace(/(^|[^*])\*([^*]+)\*/g, "$1<em>$2</em>");
  s = s.replace(/\[([^\]]+)\]\((https?:[^)]+)\)/g, '<a href="$2">$1</a>');
  s = s.replace(/\n/g, "<br/>");
  s = s.replace(new RegExp(`${FENCE}(\\d+)${FENCE}`, "g"), (_m, i) => fences[Number(i)]!);
  return s;
}
