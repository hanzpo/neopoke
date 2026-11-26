// The board's view of the daemon. Everything goes to the daemon over the tailnet
// with this browser's device token (or a Google ID token); nothing passes through Cloudflare.
export const API = import.meta.env.VITE_API_URL ?? "https://neopoke.taila023d5.ts.net";

export type Status = "backlog" | "queued" | "running" | "blocked" | "awaiting" | "done" | "failed" | "stopped";

export type Host = "ec2" | "mac";

export interface ProjectPR {
  number: number;
  title: string;
  url: string;
  state: "open" | "draft" | "merged" | "closed";
  checks?: "passing" | "failing" | "pending";
  branch?: string;
  updated_at?: string;
}

export interface Project {
  full_name: string;
  owner: string;
  name: string;
  description: string;
  homepage: string;
  default_branch: string;
  private: boolean;
  archived: boolean;
  fork: boolean;
  pushed_at: string;
  ci_status: "" | "passing" | "failing" | "pending";
  open_prs: ProjectPR[];
  hosts: Host[];
  pinned: boolean;
  default_host: "" | Host;
  default_agent: string;
  synced_at: string;
}

export interface Task {
  id: number;
  /** the prompt, without its pictures */
  goal: string;
  /** ids of pictures sent with the prompt; fetch each with `media` */
  images?: string[];
  context: string | null;
  status: Status;
  kind: "ephemeral" | "durable";
  host: Host | null;
  agent: string | null;
  agent_name?: string;
  cwd: string | null;
  /** the Rex window a durable task runs in */
  window: string | null;
  progress: string | null;
  result: string | null;
  error: string | null;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  attach: string | null;
  hidden: number;
  /** short title: the agent's own for durable tasks, else from the cheap model; null until made */
  title: string | null;
  /** one short line for a long prompt (the daemon's cheap model); null until written */
  summary: string | null;
  /** the pull request Claude opened for a Claude task, null when none */
  pr: PullRequest | null;
  /** GitHub repository ("owner/name") attached to a durable task */
  repo?: string | null;
  /** automatic git worktree directory, when isolated */
  worktree?: string | null;
  /** git branch created for the worktree */
  branch?: string | null;
  worktree_state?: "active" | "removed" | "kept" | null;
  main_checkout?: number;
}

/** A Claude task's pull request, as GitHub last reported it (looked up each minute until it is merged or closed). */
export interface PullRequest {
  url: string;
  /** owner/name */
  repo: string;
  number: number;
  title?: string;
  /** missing until GitHub has answered */
  state?: "open" | "draft" | "merged" | "closed";
  /** missing when the PR has no checks */
  checks?: "passing" | "failing" | "pending";
  branch?: string;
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
  kind: "text" | "tool" | "result" | "thinking" | "compact";
  text: string;
  /** ids of pictures sent with a message; fetch each with `media` */
  images?: string[];
}

export class AuthError extends Error {}
export class UnreachableError extends Error {}

/** A note in Hanz's vault. */
export interface Note {
  path: string;
  title: string;
  mtime: number;
  size: number;
}

export interface NoteFile {
  path: string;
  text: string;
  /** a hash of the text as read; saves send it back so the daemon can merge */
  version: string;
  mtime: number;
}

export interface Saved extends NoteFile {
  /** the note changed elsewhere since it was read, and the two were merged */
  merged: boolean;
  lost?: { loser: "ours" | "theirs"; text: string }[];
}

export interface Hit {
  path: string;
  /** 0 when the note's name matched */
  line: number;
  text: string;
}

/** One line of to do.md. */
export interface Todo {
  path: string;
  line: number;
  id: string | null;
  text: string;
  done: boolean;
  fields: Record<string, string>;
  heading: string[];
  indent: number;
  /** the task its agent:: field points at */
  task?: { id: number; status: Status; kind: Task["kind"]; title: string | null; progress: string | null };
}

export interface Todos {
  path: string;
  version: string;
  items: Todo[];
  headings: string[];
}

export interface TodoEdit {
  tick?: boolean;
  untick?: boolean;
  text?: string;
  fields?: Record<string, string>;
  move_under?: string;
  delete?: boolean;
}

export interface Layout {
  cards: Record<string, { x: number; y: number }>;
  groups: { id: string; name: string; x: number; y: number; w: number; h: number }[];
}

export interface Today {
  deadlines: { course: string; kind: string; title: string; due: string; url: string }[];
  events: { id: string; summary: string; start: string; end: string; allDay: boolean; location: string; link: string }[];
  events_error?: string;
  inbox: { id: string; from: string; subject: string; snippet: string; received: string }[];
  todos: Todo[];
  waiting: Task[];
  name?: string;
  can_archive?: boolean;
}

/** One daemon setting, as /api/settings lists it. */
export type Setting = {
  key: string;
  value: unknown;
  default?: unknown;
  description: string;
  overridden: boolean;
  label?: string;
  type?: "string" | "number" | "boolean" | "string[]";
  min?: number;
  max?: number;
  choices?: string[];
};

/** A job in the tracker. */
export type Job = {
  id: number;
  url: string;
  company: string;
  title: string;
  location: string;
  ats: string;
  source: string;
  posted_at: string | null;
  found_at: string;
  stage: string;
  stage_at: string;
  applied_at: string | null;
  notes: string;
  starred: boolean;
  tab: string;
  fill_report: string;
  fill_error: string;
};
export type FillRow = { label: string; required: boolean; status: string; key: string; value: string; confidence: number | null; reason: string };
export type FillReport = { at: string; url: string; classifier: string; steps: string[]; rows: FillRow[]; filled: number; check: number; needs: number };
export type JobMove = { from: string; to: string; note: string; at: string };
export type JobFile = { name: string; type: string; size?: number; data?: string };
export type JobProfile = {
  profile: Record<string, string>;
  customAnswers: { question: string; answer: string }[];
  workAuth: { country: string; sponsorship: string }[];
  files: Record<string, JobFile>;
  settings: Record<string, unknown>;
};
export type JobAccount = { host: string; email: string; password: string; created_at: string };

/** A tab in the box's Chrome, and whoever is working in it. */
export type ReaderEntry = {
  id: number;
  title: string;
  url: string;
  author: string;
  content: string;
  published_at: string;
  status: "unread" | "read" | "removed";
  starred: boolean;
  reading_time: number;
  feed: { id: number; title: string; site_url: string };
};
export type ReaderFeed = {
  id: number;
  title: string;
  site_url: string;
  feed_url: string;
  parsing_error_count: number;
  parsing_error_message: string;
};
export type ReaderFilter = "unread" | "starred" | "all";
export type BrowserTab = { id: string; url: string; title: string; type: string; holder?: { by: string; label?: string; since?: string }; yours?: boolean };
export type TabInput =
  | { kind: "down" | "up"; x: number; y: number; button?: string; clicks?: number; modifiers?: number }
  | { kind: "move"; x: number; y: number; modifiers?: number }
  | { kind: "wheel"; x: number; y: number; dx: number; dy: number }
  | { kind: "key"; key: string; code: string; modifiers?: number }
  | { kind: "text"; text: string }
  | { kind: "navigate"; url: string }
  | { kind: "back" | "forward" | "reload" };
export type TabMessage = { type: "frame"; data: string; w: number; h: number } | { type: "nav"; url: string } | { type: "gone" };

/** What a live tab sends: frames, its page state, and what it asks of Hanz. */
export type LiveIn =
  | { t: "frame"; data: string; w: number; h: number }
  | { t: "nav"; url: string; title: string; back: boolean; forward: boolean }
  | { t: "loading"; on: boolean }
  | { t: "dialog"; type: string; message: string; default: string }
  | { t: "files"; multiple: boolean }
  | { t: "copied"; text: string }
  | { t: "error"; error: string }
  | { t: "gone" };
/** One open connection to a live tab. */
export type TermIn = { t: "screen"; vt: string } | { t: "out"; data: Uint8Array } | { t: "error"; error: string };
export type TermConn = {
  send: (m: { t: "input"; data: string } | { t: "resize"; cols: number; rows: number }) => void;
  close: () => void;
  onMessage: (fn: (m: TermIn) => void) => void;
  onState: (fn: (open: boolean) => void) => void;
  onError?: (fn: () => void) => void;
};
export type LiveTab = {
  send: (m: Record<string, unknown>) => void;
  close: () => void;
  onMessage: (fn: (m: LiveIn) => void) => void;
  onState: (fn: (open: boolean) => void) => void;
};

/** What /api/stream pushes. */
export type Pushed =
  | { type: "hello" | "ping" | "notes" | "projects" }
  | { type: "tasks"; tasks: Task[] }
  | { type: "line"; id: number; line: string }
  | { type: "todos"; version: string };

export function client(token: string, base = API) {
  async function call<T>(method: string, path: string, body?: unknown, type = "application/json", signal?: AbortSignal): Promise<T> {
    let res: Response;
    try {
      res = await fetch(base + path, {
        method,
        headers: { authorization: `Bearer ${token}`, ...(body ? { "content-type": type } : {}) },
        body: body ? (typeof body === "string" ? body : JSON.stringify(body)) : undefined,
        signal,
      });
    } catch (e) {
      if (signal?.aborted || (e instanceof DOMException && e.name === "AbortError")) throw e;
      throw new UnreachableError("Can't reach neo. Is this device on Tailscale?");
    }
    if (res.status === 401) throw new AuthError("signed out");
    const text = await res.text().catch(() => null);
    let data: { error?: string } | null = null;
    try {
      data = text ? JSON.parse(text) : {};
    } catch {}
    if (!res.ok) throw new Error(data?.error ?? `${res.status}`);
    if (!data) throw new Error("Neo's reply was cut off. Try again.");
    return data as T;
  }
  const readerQuery = (f: ReaderFilter) =>
    new URLSearchParams({ order: "published_at", direction: "desc", limit: "200", ...(f === "unread" ? { status: "unread" } : f === "starred" ? { starred: "true" } : {}) });
  return {
    readerEntries: (f: ReaderFilter, signal?: AbortSignal) => call<{ total: number; entries: ReaderEntry[] }>("GET", `/api/reader/entries?${readerQuery(f)}`, undefined, undefined, signal),
    readerMark: (ids: number[], status: "read" | "unread") => call<unknown>("PUT", "/api/reader/entries", { entry_ids: ids, status }),
    readerStar: (id: number) => call<unknown>("PUT", `/api/reader/entries/${id}/bookmark`),
    readerFetch: async (e: ReaderEntry) => {
      const { content } = await call<{ content: string }>("GET", `/api/reader/entries/${e.id}/fetch-content?update_content=true`);
      void call<unknown>("PUT", `/api/reader/feeds/${e.feed.id}`, { crawler: true }).catch(() => {});
      return content;
    },
    readerFeeds: (signal?: AbortSignal) => call<ReaderFeed[]>("GET", "/api/reader/feeds", undefined, undefined, signal),
    readerCounts: (signal?: AbortSignal) => call<{ unreads: Record<string, number> }>("GET", "/api/reader/feeds/counters", undefined, undefined, signal),
    readerAdd: async (url: string) => {
      if (!/^https?:\/\//i.test(url)) url = `https://${url}`;
      const found = await call<{ url: string }[]>("POST", "/api/reader/discover", { url }).catch((e: Error) => {
        throw /not found/i.test(e.message) ? new Error("No feed at that address") : e;
      });
      if (!found.length) throw new Error("No feed at that address");
      const [category] = await call<{ id: number }[]>("GET", "/api/reader/categories");
      return call<{ feed_id: number }>("POST", "/api/reader/feeds", { feed_url: found[0].url, category_id: category.id });
    },
    readerRemove: (id: number) => call<unknown>("DELETE", `/api/reader/feeds/${id}`),
    readerRefresh: () => call<unknown>("PUT", "/api/reader/feeds/refresh"),
    readerImport: (opml: string) => call<unknown>("POST", "/api/reader/import", opml, "application/xml"),
    tasks: (signal?: AbortSignal) => call<Task[]>("GET", "/api/tasks", undefined, undefined, signal),
    task: (id: number, signal?: AbortSignal) => call<Task & { events: TaskEvent[] }>("GET", `/api/tasks/${id}`, undefined, undefined, signal),
    transcript: (id: number, signal?: AbortSignal) => call<TranscriptEntry[]>("GET", `/api/tasks/${id}/transcript`, undefined, undefined, signal),
    /** the reply the agent is writing right now ("" when none) */
    draft: (id: number, signal?: AbortSignal) => call<{ text: string }>("GET", `/api/tasks/${id}/draft`, undefined, undefined, signal),
    screen: (id: number, pane: number, signal?: AbortSignal) => call<{ screen: string }>("GET", `/api/tasks/${id}/screen?pane=${pane}`, undefined, undefined, signal),
    create: (b: { goal: string; kind?: string; host?: string; cwd?: string; repo?: string; backlog?: boolean; main_checkout?: boolean; agent?: string; images?: string[] }) =>
      call<Task>("POST", "/api/tasks", b),
    startTask: (id: number) => call<Task>("POST", `/api/tasks/${id}/start`),
    editTask: (id: number, b: { goal?: string; host?: string; agent?: string; repo?: string; cwd?: string; main_checkout?: boolean }) =>
      call<Task>("POST", `/api/tasks/${id}/edit`, b),
    deleteTask: (id: number) => call<{ ok: boolean }>("POST", `/api/tasks/${id}/delete`),
    removeWorktree: (id: number) => call<{ message: string }>("POST", `/api/tasks/${id}/remove-worktree`),
    projects: (signal?: AbortSignal) => call<Project[]>("GET", "/api/projects", undefined, undefined, signal),
    syncProjects: () => call<Project[]>("POST", "/api/projects/sync"),
    createProject: (b: {
      name: string;
      description?: string;
      private?: boolean;
      pinned?: boolean;
      default_host?: string;
      goal?: string;
      backlog?: boolean;
      host?: string;
      agent?: string;
      main_checkout?: boolean;
    }) => call<{ project: Project; task?: Task; task_error?: string }>("POST", "/api/projects", b),
    updateProject: (fullName: string, b: { pinned?: boolean; default_host?: string; default_agent?: string }) =>
      call<Project>("POST", `/api/projects/${fullName}`, b),
    refreshProject: (fullName: string) => call<Project>("POST", `/api/projects/${fullName}/refresh`),
    mergePR: (fullName: string, num: number, method: "squash" | "merge" | "rebase" = "squash") =>
      call<{ ok: boolean; project?: Project }>("POST", `/api/projects/${fullName}/prs/${num}/merge`, { method }),
    closePR: (fullName: string, num: number) => call<{ ok: boolean; project?: Project }>("POST", `/api/projects/${fullName}/prs/${num}/close`),
    agents: (signal?: AbortSignal) => call<Agent[]>("GET", "/api/agents", undefined, undefined, signal),
    settings: (signal?: AbortSignal) => call<Setting[]>("GET", "/api/settings", undefined, undefined, signal),
    openLogin: (host: string) => call<{ command: string }>("POST", "/api/agents/login", { host }),
    setSetting: (key: string, value: unknown) => call<{ key: string; value: unknown }>("POST", "/api/settings", { key, value }),
    resetSetting: (key: string) => call<{ key: string; value: unknown }>("POST", "/api/settings/reset", { key }),
    /** `images` are base64 strings, at most four */
    message: (id: number, text: string, images?: string[]) => call<{ message: string }>("POST", `/api/tasks/${id}/message`, { text, images }),
    shell: (id: number, command: string) => call<{ message: string }>("POST", `/api/tasks/${id}/shell`, { command }),
    /** key names (enter, escape, ctrl+c, up) and literal text typed without an Enter, in order */
    keys: (id: number, pane: number, keys: string[]) => call<{ message: string }>("POST", `/api/tasks/${id}/keys`, { pane, keys }),
    dev: (id: number, command: string | null) => call<{ message: string }>("POST", `/api/tasks/${id}/dev`, { command }),
    stop: (id: number) => call<{ message: string }>("POST", `/api/tasks/${id}/stop`),
    close: (id: number) => call<{ message: string }>("POST", `/api/tasks/${id}/close`),
    usage: (signal?: AbortSignal) => call<Usage>("GET", "/api/usage", undefined, undefined, signal),
    pairDevice: (name: string) => call<{ id: number; token: string }>("POST", "/api/devices", { name }),
    /** the newest page of turns, or the page before turn id `before`; `more` when older ones exist */
    chat: (room?: string, before?: number, signal?: AbortSignal) => {
      const q = new URLSearchParams();
      if (room) q.set("room", room);
      if (before) q.set("before", String(before));
      return call<{ room: string | null; busy: boolean; turns: ChatTurn[]; more?: boolean }>("GET", `/api/chat${q.size ? `?${q}` : ""}`, undefined, undefined, signal);
    },
    /** `images` are base64 strings, at most four */
    say: (text: string, room?: string, images?: string[]) => call<{ ok: boolean }>("POST", "/api/chat", { text, room, images }),
    media: async (id: string): Promise<Blob> => {
      const res = await fetch(`${base}/api/chat/media/${encodeURIComponent(id)}`, { headers: { authorization: `Bearer ${token}` } });
      if (res.status === 401) throw new AuthError("signed out");
      if (!res.ok) throw new Error(`${res.status}`);
      return res.blob();
    },
    channels: (signal?: AbortSignal) => call<Channel[]>("GET", "/api/channels", undefined, undefined, signal),
    mute: (room: string, muted: boolean) => call<{ ok: boolean }>("POST", `/api/channels/${encodeURIComponent(room)}/mute`, { muted }),
    logins: (signal?: AbortSignal) => call<Logins>("GET", "/api/logins", undefined, undefined, signal),
    /** the latest picture of the browser's login tab, null when there is none */
    loginShot: async (): Promise<Blob | null> => {
      const res = await fetch(`${base}/api/logins/shot`, { headers: { authorization: `Bearer ${token}` }, cache: "no-store" });
      if (res.status === 401) throw new AuthError("signed out");
      if (res.status === 404) return null;
      if (!res.ok) throw new Error(`${res.status}`);
      return res.blob();
    },
    startLogin: (site: string) => call<{ started: boolean }>("POST", `/api/logins/${encodeURIComponent(site)}/login`),
    checkLogin: (site: string) => call<SiteLogin>("POST", `/api/logins/${encodeURIComponent(site)}/check`),
    enterCode: (code: string) => call<{ ok: boolean }>("POST", "/api/logins/code", { code }),
    hide: (id: number, hidden: boolean) => call<{ ok: boolean }>("POST", `/api/tasks/${id}/hide`, { hidden }),
    hideFinished: (kind?: "durable" | "ephemeral") => call<{ hidden: number }>("POST", "/api/tasks/hide-finished", { kind }),
    notes: (signal?: AbortSignal) => call<Note[]>("GET", "/api/notes", undefined, undefined, signal),
    note: (path: string, signal?: AbortSignal) => call<NoteFile>("GET", `/api/notes/file?path=${encodeURIComponent(path)}`, undefined, undefined, signal),
    /** version "" creates the note */
    saveNote: (path: string, base: string, version: string, text: string) => call<Saved>("POST", "/api/notes/file", { path, base, version, text }),
    moveNote: (from: string, to: string) => call<{ path: string }>("POST", "/api/notes/move", { from, to }),
    deleteNote: (path: string) => call<{ ok: boolean }>("POST", "/api/notes/delete", { path }),
    searchNotes: (q: string, signal?: AbortSignal) => call<Hit[]>("GET", `/api/notes/search?q=${encodeURIComponent(q)}`, undefined, undefined, signal),
    backlinks: (path: string, signal?: AbortSignal) => call<Hit[]>("GET", `/api/notes/backlinks?path=${encodeURIComponent(path)}`, undefined, undefined, signal),
    todos: (signal?: AbortSignal) => call<Todos>("GET", "/api/todos", undefined, undefined, signal),
    addTodo: (text: string, under?: string, fields?: Record<string, string>) => call<Todo>("POST", "/api/todos", { text, under, fields }),
    editTodo: (target: string, edit: TodoEdit) => call<Todo | { ok: true }>("POST", "/api/todos/edit", { target, ...edit }),
    runTodo: (target: string, b: { kind?: string; host?: string; agent?: string; cwd?: string; note?: string } = {}) =>
      call<{ task: Task; todo: Todo }>("POST", "/api/todos/run", { target, ...b }),
    moveTodo: (target: string, b: { list?: string; before?: string; version?: string }) => call<{ ok: true }>("POST", "/api/todos/move", { target, ...b }),
    lists: (b: { op: "add" | "rename" | "delete" | "move"; name: string; to?: string; before?: string }) => call<{ headings: string[] }>("POST", "/api/todos/lists", b),
    archiveMail: (id: string) => call<{ dismissed: boolean; archived: boolean }>("POST", "/api/inbox/archive", { id }),
    canvas: (signal?: AbortSignal) => call<Layout>("GET", "/api/canvas", undefined, undefined, signal),
    saveCanvas: (l: Layout) => call<Layout>("POST", "/api/canvas", l),
    today: (signal?: AbortSignal) => call<Today>("GET", "/api/today", undefined, undefined, signal),
    jobs: (signal?: AbortSignal) => call<{ jobs: Job[]; stages: string[]; moves: Record<string, string[]> }>("GET", "/api/jobs", undefined, undefined, signal),
    job: (id: number, signal?: AbortSignal) => call<{ job: Job; history: JobMove[] }>("GET", `/api/jobs/${id}`, undefined, undefined, signal),
    addJob: (b: { url: string; company?: string; title?: string; location?: string }) => call<{ job: Job; new: boolean }>("POST", "/api/jobs", b),
    editJob: (id: number, e: Partial<Pick<Job, "company" | "title" | "location" | "notes" | "starred">>) => call<{ job: Job }>("POST", `/api/jobs/${id}`, e),
    moveJob: (id: number, stage: string, note = "") => call<{ job: Job }>("POST", `/api/jobs/${id}/stage`, { stage, note }),
    fillJob: (id: number) => call<{ job: Job }>("POST", `/api/jobs/${id}/fill`),
    jobProfile: (signal?: AbortSignal) => call<{ profile: JobProfile; accounts: JobAccount[] }>("GET", "/api/jobs/profile", undefined, undefined, signal),
    saveJobProfile: (p: JobProfile) => call<{ profile: JobProfile }>("POST", "/api/jobs/profile", p),
    browserTabs: (signal?: AbortSignal) => call<BrowserTab[]>("GET", "/api/browser/tabs", undefined, undefined, signal),
    nekoLogin: (signal?: AbortSignal) => call<{ port: number; user: string; password: string }>("GET", "/api/browser/neko", undefined, undefined, signal),
    activateTab: (id: string) => call<{ ok: boolean }>("POST", `/api/browser/tabs/${encodeURIComponent(id)}/activate`),
    openTab: (url: string) => call<BrowserTab>("POST", "/api/browser/tabs", { url }),
    closeTab: (id: string) => call<{ ok: boolean }>("POST", `/api/browser/tabs/${encodeURIComponent(id)}/close`),
    releaseTab: (id: string) => call<{ ok: boolean }>("POST", `/api/browser/tabs/${encodeURIComponent(id)}/release`),
    tabInput: (id: string, input: TabInput) => call<{ ok: boolean }>("POST", `/api/browser/tabs/${encodeURIComponent(id)}/input`, input),
    /** A live connection to a tab: frames and page state in, Hanz's input out. */
    termConn: (task: number, pane: number): TermConn => {
      const ws = new WebSocket(`${base.replace(/^http/, "ws")}/api/tasks/${task}/term?pane=${pane}`, ["bearer", token]);
      ws.binaryType = "arraybuffer";
      let onMsg: (m: TermIn) => void = () => {};
      let onState: (open: boolean) => void = () => {};
      let onErr: () => void = () => {};
      ws.onmessage = (e) => {
        if (e.data instanceof ArrayBuffer) return onMsg({ t: "out", data: new Uint8Array(e.data) });
        try {
          onMsg(JSON.parse(String(e.data)) as TermIn);
        } catch {}
      };
      ws.onopen = () => onState(true);
      ws.onclose = () => onState(false);
      ws.onerror = () => onErr();
      return {
        send: (m) => ws.readyState === WebSocket.OPEN && ws.send(JSON.stringify(m)),
        close: () => ws.close(),
        onMessage: (fn) => (onMsg = fn),
        onState: (fn) => (onState = fn),
        onError: (fn) => (onErr = fn),
      };
    },
    liveTab: (id: string): LiveTab => {
      const ws = new WebSocket(`${base.replace(/^http/, "ws")}/api/browser/tabs/${encodeURIComponent(id)}/ws`, ["bearer", token]);
      let onMsg: (m: LiveIn) => void = () => {};
      let onState: (open: boolean) => void = () => {};
      ws.onmessage = (e) => {
        try {
          onMsg(JSON.parse(String(e.data)) as LiveIn);
        } catch {}
      };
      ws.onopen = () => onState(true);
      ws.onclose = () => onState(false);
      return {
        send: (m) => ws.readyState === WebSocket.OPEN && ws.send(JSON.stringify(m)),
        close: () => ws.close(),
        onMessage: (fn) => (onMsg = fn),
        onState: (fn) => (onState = fn),
      };
    },
    /** A tab's frames and navigations until the signal aborts. */
    watchTab: (id: string, on: (m: TabMessage) => void, signal: AbortSignal) => sse(`/api/browser/tabs/${encodeURIComponent(id)}/live`, on, signal),
    /** Calls on for each pushed change until the signal aborts; resolves when the stream ends. */
    stream: (on: (p: Pushed) => void, signal: AbortSignal) => sse("/api/stream", on, signal),
  };
  async function sse<T>(path: string, on: (m: T) => void, signal: AbortSignal) {
    {
      const res = await fetch(`${base}${path}`, { headers: { authorization: `Bearer ${token}` }, signal, cache: "no-store" });
      if (res.status === 401) throw new AuthError("signed out");
      if (!res.ok || !res.body) throw new Error(`${res.status}`);
      const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
      let buf = "";
      for (;;) {
        const { value, done } = await reader.read();
        if (done) return;
        buf += value;
        let i: number;
        while ((i = buf.indexOf("\n\n")) >= 0) {
          const frame = buf.slice(0, i);
          buf = buf.slice(i + 2);
          const data = frame.split("\n").filter((l) => l.startsWith("data: ")).map((l) => l.slice(6)).join("");
          if (data) {
            try {
              on(JSON.parse(data) as T);
            } catch {}
          }
        }
      }
    }
  }
}

export type Api = ReturnType<typeof client>;

export interface Agent {
  id: string;
  name: string;
  default: boolean;
}

export type Usage = { go?: GoUsage | null } & { [agent: string]: AgentLimits | GoUsage | null | undefined };
export type AgentLimits = { at?: string } & { [window: string]: Window | string | undefined };
export interface GoUsage {
  rolling?: GoWindow;
  weekly?: GoWindow;
  monthly?: GoWindow;
  at?: string;
}
export interface GoWindow {
  percent: number;
  resetsAt: string;
}
export interface Window {
  used_percentage: number;
  resets_at: number;
  window_minutes?: number;
}

/** A site neo logs itself into (the sites.logins setting) and what it knows about it. */
export interface SiteLogin {
  site: string;
  hosts: string[];
  loginUrl: string;
  doneOrigin: string;
  credentialsSite: string;
  /** whether secrets/site-<credentialsSite>.json exists */
  credentials: boolean;
  /** when the running login started, null when none is running */
  running: string | null;
  /** Duo texted Hanz a passcode and this site's login is waiting for it */
  waitingForCode: boolean;
  /** automatic logins are paused after a failure until then */
  pausedUntil: string | null;
  pauseReason?: string;
  last: { started: string; finished: string; ok: boolean; message: string; asked: boolean } | null;
  /** how: "login" (an attempt finished), "expired" (a fetch found it gone) or "check" */
  session: { loggedIn: boolean; at: string; how: "login" | "expired" | "check" } | null;
}

export type LoginPhase = "starting" | "signing_in" | "duo" | "code" | "verifying" | "done" | "failed";

/** What the browser's running (or last) login is doing. Times are epoch seconds. */
export interface LiveLogin {
  site?: string;
  url: string;
  running: boolean;
  phase: LoginPhase;
  started_at: number;
  finished_at: number | null;
  ok: boolean | null;
  error: string | null;
  steps: { at: number; text: string }[];
  shot_at: number | null;
}

export interface Logins {
  sites: SiteLogin[];
  live: LiveLogin | null;
  /** false when the browser sidecar did not answer */
  browser: boolean;
}
