// The board's view of the daemon. Everything goes to the daemon over the tailnet
// with this browser's device token (or a Google ID token); nothing passes through Cloudflare.
export const CLIENT_ID =
  import.meta.env.VITE_GOOGLE_CLIENT_ID ?? "108010140874-eq3vc8tnjp06csv2d7gf7dmlssmrum07.apps.googleusercontent.com";
export const API = import.meta.env.VITE_API_URL ?? "https://neopoke.taila023d5.ts.net";

export type Status = "queued" | "running" | "blocked" | "awaiting" | "done" | "failed" | "stopped";

export interface Task {
  id: number;
  goal: string;
  context: string | null;
  status: Status;
  kind: "ephemeral" | "durable";
  host: "ec2" | "mac" | null;
  /** "rex" when a Mac Claude task runs in Rex instead of tmux (experimental); null is tmux */
  terminal: "rex" | null;
  cwd: string | null;
  tmux: string | null;
  progress: string | null;
  result: string | null;
  error: string | null;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  attach: string | null;
  hidden: number;
  /** short title: Claude's own for Claude tasks, else from the cheap model; null until made */
  title: string | null;
  /** one short line for a long prompt (the daemon's cheap model); null until written */
  summary: string | null;
}

export interface ChatTurn {
  id: number;
  /** system: a notice a recipe or the scheduler posted into the room */
  role: "user" | "assistant" | "system";
  text: string;
  ts: string;
  /** ids of pictures sent with the turn; fetch each with `media` */
  images?: string[];
}

/** A conversation the apps show: neo itself, or a room a recipe posts into, where neo
 *  answers with that room's context. */
export interface Channel {
  id: string;
  name: string;
  kind: "main" | "swejobs" | "inbox" | "school" | (string & {});
  muted: boolean;
  busy: boolean;
  last: { role: string; text: string; ts: string } | null;
}

export interface TaskEvent {
  id: number;
  ts: string;
  kind: string;
  text: string;
}

export interface TranscriptEntry {
  ts: string | null;
  role: "user" | "assistant";
  kind: "text" | "tool" | "result" | "thinking";
  text: string;
  /** ids of pictures sent with a message; fetch each with `media` */
  images?: string[];
}

export class AuthError extends Error {}

export function client(token: string) {
  async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
    let res: Response;
    try {
      res = await fetch(API + path, {
        method,
        headers: { authorization: `Bearer ${token}`, ...(body ? { "content-type": "application/json" } : {}) },
        body: body ? JSON.stringify(body) : undefined,
      });
    } catch {
      throw new Error("Can't reach neo. Is this device on Tailscale?");
    }
    if (res.status === 401) throw new AuthError("signed out");
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error ?? `${res.status}`);
    return data as T;
  }
  return {
    tasks: () => call<Task[]>("GET", "/api/tasks"),
    task: (id: number) => call<Task & { events: TaskEvent[] }>("GET", `/api/tasks/${id}`),
    transcript: (id: number) => call<TranscriptEntry[]>("GET", `/api/tasks/${id}/transcript`),
    /** the reply Claude is writing right now ("" when none) */
    draft: (id: number) => call<{ text: string }>("GET", `/api/tasks/${id}/draft`),
    screen: (id: number, pane: number) => call<{ screen: string }>("GET", `/api/tasks/${id}/screen?pane=${pane}`),
    create: (b: { goal: string; kind?: string; host?: string; cwd?: string; terminal?: "rex" }) => call<Task>("POST", "/api/tasks", b),
    /** `images` are base64 strings, at most four */
    message: (id: number, text: string, images?: string[]) => call<{ message: string }>("POST", `/api/tasks/${id}/message`, { text, images }),
    shell: (id: number, command: string) => call<{ message: string }>("POST", `/api/tasks/${id}/shell`, { command }),
    dev: (id: number, command: string | null) => call<{ message: string }>("POST", `/api/tasks/${id}/dev`, { command }),
    stop: (id: number) => call<{ message: string }>("POST", `/api/tasks/${id}/stop`),
    close: (id: number) => call<{ message: string }>("POST", `/api/tasks/${id}/close`),
    usage: () => call<Usage>("GET", "/api/usage"),
    pairDevice: (name: string) => call<{ id: number; token: string }>("POST", "/api/devices", { name }),
    /** the newest page of turns, or the page before turn id `before`; `more` when older ones exist */
    chat: (room?: string, before?: number) => {
      const q = new URLSearchParams();
      if (room) q.set("room", room);
      if (before) q.set("before", String(before));
      return call<{ room: string | null; busy: boolean; turns: ChatTurn[]; more?: boolean }>("GET", `/api/chat${q.size ? `?${q}` : ""}`);
    },
    /** `images` are base64 strings, at most four */
    say: (text: string, room?: string, images?: string[]) => call<{ ok: boolean }>("POST", "/api/chat", { text, room, images }),
    media: async (id: string): Promise<Blob> => {
      const res = await fetch(`${API}/api/chat/media/${encodeURIComponent(id)}`, { headers: { authorization: `Bearer ${token}` } });
      if (res.status === 401) throw new AuthError("signed out");
      if (!res.ok) throw new Error(`${res.status}`);
      return res.blob();
    },
    channels: () => call<Channel[]>("GET", "/api/channels"),
    mute: (room: string, muted: boolean) => call<{ ok: boolean }>("POST", `/api/channels/${encodeURIComponent(room)}/mute`, { muted }),
    hide: (id: number, hidden: boolean) => call<{ ok: boolean }>("POST", `/api/tasks/${id}/hide`, { hidden }),
    hideFinished: (kind?: "durable" | "ephemeral") => call<{ hidden: number }>("POST", "/api/tasks/hide-finished", { kind }),
  };
}

export type Api = ReturnType<typeof client>;

export interface Usage {
  claude?: { five_hour?: Window; seven_day?: Window; at?: string } | null;
  go?: { rolling?: GoWindow; weekly?: GoWindow; monthly?: GoWindow; at?: string } | null;
}
export interface GoWindow {
  percent: number;
  resetsAt: string;
}
export interface Window {
  used_percentage: number;
  resets_at: number;
}
