// neopoke daemon: bridges Matrix <-> pi (with the neopoke router).
//
// Each Matrix room gets its own pi RPC session, so conversations stay separate.
// The bot only acts on messages from configured owners. Encrypted rooms are
// skipped with a one-time notice, because this client has no E2EE.
import { mkdirSync } from "node:fs";
import { hostname } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { loadConfig, type DaemonConfig } from "./config.ts";
import { MatrixClient, type RoomMessage } from "../matrix/client.ts";
import { PiRpc } from "../rpc/pi-rpc.ts";
import {
  DEFAULT_POLICY,
  SESSION_QUESTIONS,
  idleDecision,
  topicDecision,
  pushTurn,
  type Turn,
  type FreshDecision,
} from "./session-policy.ts";
import { JevClient, DecisionLog } from "../../../../packages/jev/src/index.ts";
import { loadNeopokeEnv } from "../../../../packages/router/src/env.ts";
import { modelFor } from "../../../../packages/router/src/models.ts";
import { DurableTasks, hostLostHint } from "../tasks/durable.ts";
import { startBoard, taskLink } from "./board.ts";
import { UsageService } from "./usage.ts";
import { DeviceStore } from "./devices.ts";
import { ChannelStore, ensureChannels } from "./channels.ts";
import { Apns, Pusher, type PushMessage } from "./push.ts";
import { GoogleIdVerifier } from "./google-id.ts";
import { hostConfigs } from "../tasks/tmux.ts";
import { KIND_QUESTIONS, kindDecision } from "../tasks/judge.ts";
import { generateTitle, promptAsTitle } from "../tasks/titles.ts";
import { TaskStore, type Task, type TaskKind } from "../tasks/store.ts";
import { TaskRunner } from "../tasks/runner.ts";
import { startApi } from "./api.ts";
import { GoogleAuth } from "../google/auth.ts";
import { Gmail } from "../google/gmail.ts";
import { Calendar } from "../google/calendar.ts";
import { SiteLogin } from "../sites/login.ts";
import { NoticeQueue } from "./notices.ts";
import { randomBytes } from "node:crypto";
import { appendFileSync, writeFileSync } from "node:fs";
import { MemoryStore } from "../memory/store.ts";
import { MemoryService } from "../memory/service.ts";
import { HistoryStore } from "../history/store.ts";
import { HistoryService } from "../history/service.ts";
import { SettingsStore } from "../settings/store.ts";
import { ScheduleStore } from "../scheduler/store.ts";
import { Scheduler } from "../scheduler/service.ts";
import { cleanupArtifacts, loadArtifacts, MAX_ARTIFACT_BYTES } from "../artifacts/service.ts";
import { BadImage, ChatMedia, MAX_IMAGE_BYTES, pictureMarker } from "./chat-media.ts";

interface Room {
  pi?: PiRpc;
  busy: boolean;
  queue: RoomMessage[];
  warnedEncrypted: boolean;
  /** compact transcript of the current thread, for the session policy */
  recent: Turn[];
  lastActivity: number;
  /** id of the current pi session, for the history store */
  thread: string;
}

/** How neo should relay a finished task: the gist, with the full report one tap away. */
const RELAY_BRIEFLY =
  "Relay this to Hanz in your own words, briefly: one or two short sentences (under 40 words) on the outcome and anything he must decide. No lists, headings or details; a link to the full report is added after your message, so don't repeat it. If Claude is awaiting instructions, end by asking what's next.";

class Daemon {
  private cfg: DaemonConfig;
  private mx: MatrixClient;
  private rooms = new Map<string, Room>();
  private jev = new JevClient();
  private store: TaskStore;
  private media: ChatMedia;
  private runner: TaskRunner;
  private durable: DurableTasks;
  private usage: UsageService;
  private apiPort = 0;
  private memory: MemoryService;
  private history: HistoryService;
  private settings: SettingsStore;
  private orphanNotices: { room: string; text: string }[] = [];
  private scheduler: Scheduler;
  private apiUrl = "";
  private apiToken = "";
  /** Notices the scheduler posted that the manager has not been shown yet. */
  private notices = new NoticeQueue();
  /** paired devices; set when the board starts */
  private devices?: DeviceStore;
  /** the rooms the apps show as channels */
  private channels: ChannelStore;
  private pusher: Pusher;

  /** Push something posted into a channel to the phone, unless that channel is muted. */
  private pushChat(roomId: string, text: string) {
    const ch = this.channels.get(roomId);
    if (!ch || ch.muted) return;
    const main = ch.kind === "main";
    void this.pusher.notify({
      title: main ? "neo" : ch.name,
      body: text,
      thread: main ? "chat" : `chat-${ch.kind}`,
      data: { chat: true, room: roomId },
    });
  }

  /** Post a notice into a room and record it: Matrix, history, and the manager's next turn. */
  async postNotice(roomId: string, text: string, source = "notice"): Promise<void> {
    await this.mx.sendText(roomId, text);
    this.pushChat(roomId, text);
    const room = this.rooms.get(roomId);
    this.history.store.add(roomId, room?.thread ?? "system", "system", `[${source}] ${text}`);
    this.notices.push(roomId, text);
  }

  private google: GoogleAuth;
  private gmail: Gmail;
  private calendar: Calendar;
  private sites: SiteLogin;
  /** Post a notice to the notify room (setting) or, failing that, the first room we know. */
  async notifyRoom(text: string): Promise<void> {
    const room = this.settings.get<string>("notify.room") || [...this.rooms.keys()][0];
    if (!room) return;
    await this.postNotice(room, text, "daemon");
  }
  /** Append-only action log at $NEOPOKE_HOME/audit.jsonl: manager API mutations and worker tool calls. */
  audit(entry: Record<string, unknown>) {
    try {
      appendFileSync(join(this.cfg.home, "audit.jsonl"), JSON.stringify({ ts: new Date().toISOString(), ...entry }) + "\n", {
        mode: 0o600,
      });
    } catch (e) {
      console.error("[neopoke] audit write failed", e);
    }
  }
  private decisions = new DecisionLog(
    process.env.NEOPOKE_DECISIONS ?? join(process.env.NEOPOKE_HOME ?? join(process.env.HOME ?? "", ".neopoke"), "decisions.jsonl"),
  );

  constructor(cfg: DaemonConfig) {
    this.cfg = cfg;
    this.mx = new MatrixClient(cfg.matrix);
    this.pusher = new Pusher(Apns.load(cfg.home), () => this.devices);
    mkdirSync(cfg.workspace, { recursive: true });
    this.media = new ChatMedia(cfg.workspace);
    const dbPath = join(dirname(cfg.workspace), "neopoke.db");
    this.channels = new ChannelStore(dbPath);
    this.store = new TaskStore(dbPath);
    this.settings = new SettingsStore(dbPath);
    this.google = new GoogleAuth(join(cfg.home, "secrets"));
    this.gmail = new Gmail(this.google);
    this.calendar = new Calendar(this.google);
    this.sites = new SiteLogin({
      secretsDir: join(cfg.home, "secrets"),
      settings: this.settings,
      sidecar: process.env.NEOPOKE_BROWSER_URL ?? "http://127.0.0.1:7332",
      notify: (t) => this.notifyRoom(t),
    });
    this.memory = new MemoryService(new MemoryStore(dbPath), { jev: this.jev, log: this.decisions });
    this.history = new HistoryService(new HistoryStore(dbPath), this.jev, this.decisions);
    console.log(`[neopoke] google: ${this.google.configured ? "connected (" + this.google.scopes().length + " scopes)" : "not connected"}`);
    console.log(`[neopoke] memory: ${this.memory.store.count()} live fact(s), history: ${this.history.store.count()} turn(s)`);
    const orphanRows = this.store.list(undefined, true).filter((t) => t.status === "running" || t.status === "blocked");
    const orphaned = this.store.failOrphans("daemon restarted");
    if (orphaned) console.log(`[neopoke] marked ${orphaned} orphaned task(s) failed`);
    this.orphanNotices = orphanRows.map((t) => ({
      room: t.room_id,
      text: `Task #${t.id} ("${t.goal.slice(0, 80)}") was interrupted by a restart${t.status === "blocked" ? " while waiting on you" : ""}; ask again if you still want it.`,
    }));
    this.runner = new TaskRunner(this.store, {
      workspace: cfg.workspace,
      workerPromptFile: WORKER_FILE,
      workerExtensions: [WORKER_TOOLS_FILE],
      workerModel: () => modelFor("ephemeral"),
      workerUser: process.env.NEOPOKE_WORKER_USER || undefined,
      audit: (e) => this.audit(e),
      workerEnv: {
        NEOPOKE_BROWSER_URL: process.env.NEOPOKE_BROWSER_URL ?? "http://127.0.0.1:7332",
        NEOPOKE_ROLE: "worker",
        ...(process.env.NEOPOKE_WORKER_USER
          ? {
              HOME: process.env.NEOPOKE_WORKER_HOME ?? `/home/${process.env.NEOPOKE_WORKER_USER}`,
              ...(process.env.PI_CODING_AGENT_DIR ? { PI_CODING_AGENT_DIR: process.env.PI_CODING_AGENT_DIR } : {}),
            }
          : {}),
      },
      maxConcurrent: () => this.settings.get<number>("workers.max_concurrent"),
      onFinished: (t) => this.onTaskFinished(t),
      onBlocked: (t, q) => this.onTaskBlocked(t, q),
    });
    this.scheduler = new Scheduler(
      new ScheduleStore(dbPath),
      this.store,
      this.runner,
      process.env.NEOPOKE_SCRIPTS_DIR ?? join(dirname(cfg.workspace), "scripts"),
      (j, e) => this.relayToManager(j.room_id, `[system] Scheduled job "${j.name}" failed: ${e}`),
    );
    this.usage = new UsageService(cfg.home);
    this.durable = new DurableTasks({
      store: this.store,
      hosts: hostConfigs(process.env, () => this.apiPort),
      jev: this.jev,
      log: this.decisions,
      onFinished: (t) => this.onTaskFinished(t),
      onBlocked: (t, q) => this.onTaskBlocked(t, q),
      picture: (id) => {
        const m = this.media.read(id);
        return m && { data: m.data, path: this.media.path(id) };
      },
      // A queued task whose host refuses neopoke (a key the Mac no longer accepts) never
      // starts by retrying: tell Hanz once, per distinct cause.
      onHostLost: (t, note) => {
        const why = hostLostHint({ message: note });
        void this.postNotice(
          t.room_id,
          `(task note) Task #${t.id} is waiting to run on its host: ${note}${why ? ` — ${why}, and retrying won't fix it` : " — and retrying won't fix it"}. The task stays queued and will start on its own once the host lets neopoke in.`,
          "durable host",
        );
      },
    });
  }

  /** The agents board API (loopback; published to the tailnet by `tailscale serve`).
   *  Off unless NEOPOKE_BOARD_EMAILS lists who may sign in. */
  private async startBoard() {
    const emails = (process.env.NEOPOKE_BOARD_EMAILS ?? "")
      .split(",")
      .map((e) => e.trim())
      .filter(Boolean);
    if (!emails.length) return console.log("[board] off (NEOPOKE_BOARD_EMAILS not set)");
    const clientId = process.env.NEOPOKE_BOARD_CLIENT_ID ?? "108010140874-eq3vc8tnjp06csv2d7gf7dmlssmrum07.apps.googleusercontent.com";
    const { port } = await startBoard(
      {
        store: this.store,
        runner: this.runner,
        durable: this.durable,
        verifier: new GoogleIdVerifier(clientId, emails),
        usage: this.usage,
        devices: (this.devices = new DeviceStore(join(dirname(this.cfg.workspace), "neopoke.db"))),
        chat: {
          turns: (room) => {
            const roomId = this.channelRoom(room);
            return {
              room: roomId ?? null,
              busy: this.busy(roomId),
              turns: roomId
                ? this.history.store.chatTurns(roomId, 50).map((t) => ({
                    id: t.id,
                    role: t.role,
                    text: t.text,
                    ts: t.ts,
                    ...(t.media ? { images: JSON.parse(t.media) as string[] } : {}),
                  }))
                : [],
            };
          },
          send: (text, room, images) => this.boardMessage(text, this.channelRoom(room), images),
          media: (id) => this.media.read(id),
          channels: () =>
            this.channels.list().map((c) => {
              const last = this.history.store.chatTurns(c.room_id, 1)[0];
              return {
                id: c.room_id,
                name: c.name,
                kind: c.kind,
                muted: !!c.muted,
                busy: this.busy(c.room_id),
                last: last ? { role: last.role, text: last.text.slice(0, 200) || (last.media ? "Picture" : ""), ts: last.ts } : null,
              };
            }),
          mute: (room, muted) => this.channels.setMuted(room, muted),
        },
        chooseKind: (goal, context) => this.chooseKind(goal, context),
        pictures: this.media,
        defaultRoom: () => this.boardRoom(),
        audit: (e) => this.audit(e),
        origins: (process.env.NEOPOKE_BOARD_ORIGINS ?? "https://agents.hanzpo.com,http://localhost:5173").split(","),
      },
      Number(process.env.NEOPOKE_BOARD_PORT ?? 7340),
    );
    console.log(`[board] api on 127.0.0.1:${port}`);
  }

  private titling = false;

  /** Give untitled tasks a short title for their cards, a few at a time, newest first:
   *  a short prompt as it is, a Claude task's own title once it has one, otherwise the
   *  cheap `title` model. Also backfills older tasks. */
  private async titleTasks() {
    if (this.titling) return;
    this.titling = true;
    try {
      for (const t of this.store.untitled(10)) {
        const short = promptAsTitle(t.goal);
        if (short) {
          this.store.setTitle(t.id, short, true);
          continue;
        }
        if (t.kind === "durable") {
          await this.durable.refreshTitle(t.id).catch(() => {});
          if (this.store.get(t.id)?.title) continue;
        }
        const title = await generateTitle(t.goal, modelFor("title"));
        if (title) this.store.setTitle(t.id, title, true);
      }
    } finally {
      this.titling = false;
    }
  }

  /** The main channel: neo's own conversation, which the apps open on. */
  private boardRoom(): string | undefined {
    return this.channels.byKind("main")?.room_id || process.env.NEOPOKE_BOARD_ROOM || this.history.store.latestUserRoom();
  }

  /** A room the apps asked for, if it is a channel; otherwise the main one. Never an
   *  arbitrary room, so the board can't be used to post anywhere the bot happens to be. */
  private channelRoom(room?: string): string | undefined {
    return room && this.channels.get(room) ? room : this.boardRoom();
  }

  private busy(roomId?: string): boolean {
    const room = roomId ? this.rooms.get(roomId) : undefined;
    return !!room && (room.busy || room.queue.length > 0);
  }

  /** A message typed on the board: same room, thread, memory and queue as Matrix. It is
   *  mirrored into Matrix first so the room stays the complete record. */
  private async boardMessage(text: string, roomId = this.boardRoom(), raw: Buffer[] = []) {
    if (!roomId) throw new Error("no chat room yet");
    const images = raw.map((b) => this.media.save(b));
    for (const img of images)
      await this.mx.sendMedia(roomId, img.data, { name: img.id, mime: img.mime, caption: "[from the board]" }).catch(() => {});
    if (text) await this.mx.sendText(roomId, `[from the board] ${text}`).catch(() => {});
    const room = this.room(roomId);
    room.queue.push({ roomId, eventId: "", sender: this.cfg.owners[0] ?? "", body: text, ts: Date.now(), encrypted: false, images });
    if (!room.busy) void this.drain(roomId);
  }

  /** Jev picks ephemeral (cheap worker) or durable (Claude Code in tmux) when the manager does not say. */
  private async chooseKind(goal: string, context?: string): Promise<TaskKind> {
    if (!this.jev.configured) return "ephemeral";
    const state = { goal, message: context ?? "" };
    try {
      const res = await this.jev.evaluate(state, KIND_QUESTIONS);
      const kind = kindDecision(res.answers);
      this.decisions.record("tasks.kind", state, KIND_QUESTIONS, res, { kind });
      return kind;
    } catch {
      return "ephemeral";
    }
  }

  private room(roomId: string): Room {
    let r = this.rooms.get(roomId);
    if (!r) {
      r = { busy: false, queue: [], warnedEncrypted: false, recent: [], lastActivity: 0, thread: newThreadId() };
      this.rooms.set(roomId, r);
    }
    return r;
  }

  private isOwner(mxid: string): boolean {
    return this.cfg.owners.includes(mxid);
  }

  async start() {
    // Loopback API token: fresh per boot, held by the daemon and its manager sessions only.
    // Written 0600 so deploy.sh (as neo) can drain; workers run as another user and never see it.
    this.apiToken = randomBytes(24).toString("hex");
    writeFileSync(join(this.cfg.home, ".api-token"), this.apiToken, { mode: 0o600 });
    const port = await startApi(
      {
        token: this.apiToken,
        audit: (e) => this.audit(e),
        store: this.store,
        runner: this.runner,
        durable: this.durable,
        usage: this.usage,
        chooseKind: (goal, context) => this.chooseKind(goal, context),
        memory: this.memory,
        history: this.history,
        scheduler: this.scheduler,
        settings: this.settings,
        google: this.google,
        gmail: this.gmail,
        calendar: this.calendar,
        sites: this.sites,
        notify: (room, text, source) => this.postNotice(room, text, source),
        alert: (t) => void this.notifyRoom(t),
      },
      Number(process.env.NEOPOKE_API_PORT ?? 7331),
    );
    this.apiUrl = `http://127.0.0.1:${port}`;
    this.apiPort = port;
    console.log(`[neopoke] task api on ${this.apiUrl}`);
    this.runner.pump();
    // Durable tasks live in tmux and survive restarts: re-adopt, then keep a watchdog going.
    await this.durable.adopt().catch((err) => console.error("[durable] adopt failed:", (err as Error).message));
    setInterval(() => void this.durable.tick().catch((err) => console.error("[durable] tick:", (err as Error).message)), 60_000).unref();
    this.durable.pump();
    setInterval(() => void this.titleTasks(), 30_000).unref();
    void this.titleTasks();
    // The apps' channels: main neo, plus a room for each recipe feed (created on first boot).
    await ensureChannels(
      this.channels,
      this.settings,
      process.env.NEOPOKE_BOARD_ROOM || this.settings.get<string>("notify.room") || this.history.store.latestUserRoom(),
      (name, topic) => this.mx.createRoom({ name, topic, invite: this.cfg.owners }),
    ).catch((err) => console.error("[channels]", (err as Error).message));
    await this.startBoard();
    this.scheduler.start();
    const who = await this.mx.whoami();
    console.log(`[neopoke] logged in as ${who}; owners=${this.cfg.owners.join(", ")}`);

    this.mx.onInvite(async (roomId, inviter) => {
      if (!this.isOwner(inviter)) {
        console.log(`[neopoke] ignoring invite from non-owner ${inviter}`);
        return;
      }
      try {
        await this.mx.joinRoom(roomId);
        console.log(`[neopoke] joined ${roomId} (invited by ${inviter})`);
        await this.mx.sendText(roomId, "neo here. Ask me anything. `/new` starts a fresh thread, `/ping` checks I'm alive.");
      } catch (err) {
        console.error(`[neopoke] failed to join ${roomId}:`, (err as Error).message);
      }
    });

    this.mx.onMessage((m) => this.onMessage(m));

    for (const n of this.orphanNotices.splice(0)) await this.mx.sendText(n.room, n.text).catch(() => {});

    // Announce readiness to owners who share a DM will happen when they message.
    await this.mx.start();
  }

  private async onMessage(m: RoomMessage) {
    if (!this.isOwner(m.sender)) return;
    const room = this.room(m.roomId);
    if (m.encrypted) {
      if (!room.warnedEncrypted) {
        room.warnedEncrypted = true;
        await this.mx
          .sendText(
            m.roomId,
            "This room is encrypted and I can't read it yet. Start an unencrypted room with me (in Element: New room, turn Encryption off) and invite me there.",
          )
          .catch(() => {});
      }
      return;
    }
    if (m.image) {
      try {
        if ((m.image.size ?? 0) > MAX_IMAGE_BYTES) throw new BadImage(`image over ${MAX_IMAGE_BYTES / 1024 / 1024} MB`);
        m.images = [this.media.save(await this.mx.download(m.image.url, MAX_IMAGE_BYTES))];
      } catch (err) {
        await this.mx.sendText(m.roomId, `I couldn't open that picture (${(err as Error).message}).`).catch(() => {});
        return;
      }
    }
    room.queue.push(m);
    if (!room.busy) void this.drain(m.roomId);
  }

  private async drain(roomId: string) {
    const room = this.room(roomId);
    room.busy = true;
    try {
      while (room.queue.length > 0) {
        const m = room.queue.shift()!;
        if (m.eventId) await this.mx.markRead(roomId, m.eventId).catch(() => {});
        await this.handle(roomId, room, m);
      }
    } finally {
      room.busy = false;
    }
  }

  private async handle(roomId: string, room: Room, m: RoomMessage) {
    const images = m.images ?? [];
    // What the thread policy, memory and history see for a picture sent without words.
    const body = m.body.trim() || (images.length ? `[sent ${images.length === 1 ? "a picture" : `${images.length} pictures`}]` : "");

    // Lightweight built-in commands handled by the daemon (neo's prompt documents these).
    if (body === "/new") {
      this.resetThread(room);
      await this.mx.sendText(roomId, "Started a fresh thread.");
      return;
    }
    if (body === "/ping") {
      await this.mx.sendText(roomId, "pong");
      return;
    }

    // Automatic thread boundaries: idle timeout, or a clear topic change (Jev).
    const decision = await this.freshDecision(roomId, room, body);
    if (decision.fresh) {
      console.log(`[neopoke:${roomId}] new thread (${decision.reason})`);
      this.resetThread(room);
    }
    room.lastActivity = Date.now();

    if (!room.pi) {
      room.pi = this.spawnManager(roomId);
    }

    await this.mx.setTyping(roomId, true).catch(() => {});
    const t0 = Date.now();
    try {
      const recallMax = this.settings.get<number>("memory.recall_max");
      const picks = recallMax > 0 ? (await this.memory.recall(body, room.recent)).slice(0, recallMax) : [];
      const memoryBlock = this.memory.renderBlock(picks);
      const noticeBlock = this.notices.take(roomId);
      // The model sees the pictures; the paths let neo hand them to a worker.
      const attached = images.map((i) => pictureMarker(this.media.path(i.id))).join("\n");
      const prompt = [memoryBlock, noticeBlock, m.body.trim(), attached].filter(Boolean).join("\n\n");
      const reply = await room.pi.prompt(
        prompt,
        undefined,
        images.map((i) => ({ type: "image" as const, data: i.data.toString("base64"), mimeType: i.mime })),
      );
      if (isRealReply(reply)) {
        await this.mx.sendText(roomId, reply);
        this.pushChat(roomId, reply);
      } else console.log(`[neopoke:${roomId}] manager produced no text; nothing posted`);
      const priorRecent = room.recent;
      room.recent = pushTurn(pushTurn(room.recent, { role: "user", text: body }), { role: "assistant", text: reply });
      room.lastActivity = Date.now();
      this.history.store.add(
        roomId,
        room.thread,
        "user",
        m.body.trim(),
        undefined,
        images.map((i) => i.id),
      );
      this.history.store.add(roomId, room.thread, "assistant", reply);
      // Off the critical path: decide whether this message taught us something.
      if (m.body.trim())
        void this.memory.ingest(body, priorRecent, roomId).catch((err) => console.error("[memory] ingest error:", (err as Error).message));
      console.log(`[neopoke:${roomId}] replied in ${((Date.now() - t0) / 1000).toFixed(1)}s`);
    } catch (err) {
      const msg = (err as Error).message;
      console.error(`[neopoke:${roomId}] error:`, msg);
      // A broken pi process should not wedge the room; drop it so the next turn respawns.
      room.pi?.close();
      room.pi = undefined;
      await this.mx.sendText(roomId, `Something went wrong: ${msg}`).catch(() => {});
    } finally {
      await this.mx.setTyping(roomId, false).catch(() => {});
    }
  }
  /** Put what a worker delivered into the chat history too, so the apps show it beside
   *  neo's messages. Pictures are kept to show; other files are only named. */
  private recordArtifact(roomId: string, data: Uint8Array, name: string, caption?: string) {
    const thread = this.rooms.get(roomId)?.thread ?? "system";
    let id: string | undefined;
    try {
      id = this.media.save(Buffer.from(data), MAX_ARTIFACT_BYTES).id;
    } catch {}
    this.history.store.add(
      roomId,
      thread,
      "assistant",
      id ? (caption ?? "") : [`Sent ${name}`, caption].filter(Boolean).join("\n\n"),
      undefined,
      id ? [id] : undefined,
    );
  }

  private spawnManager(roomId: string): PiRpc {
    return new PiRpc({
      cwd: this.cfg.workspace,
      sessionName: `matrix:${roomId.slice(0, 12)}`,
      systemPromptFile: PERSONA_FILE,
      contextText: sessionContext(roomId, this.cfg),
      extensions: [MANAGER_TOOLS_FILE],
      // The manager gets exactly its own tools. Package tools (web search etc.)
      // belong to workers; drop the allowlist to let neo use them directly.
      // the manager extension pins its own tool set at session_start; the router keeps the model on the gatekeeper
      args: ["--no-builtin-tools", "--model", modelFor("gatekeeper")],
      env: { NEOPOKE_DAEMON_URL: this.apiUrl, NEOPOKE_ROOM_ID: roomId, NEOPOKE_API_TOKEN: this.apiToken },
      onNotice: (t) => console.log(`[neopoke:${roomId}] ${t}`),
    });
  }

  /** Tell the manager something happened; it phrases the update for Hanz. `push` turns
   *  the reply into a more specific notification than the plain chat one; `task` appends a
   *  link to it, added here rather than left to the model so it's always there and right. */
  private async relayToManager(roomId: string, notice: string, push?: (reply: string) => PushMessage, task?: number) {
    const room = this.room(roomId);
    if (!room.pi) room.pi = this.spawnManager(roomId);
    room.lastActivity = Date.now();
    await this.mx.setTyping(roomId, true).catch(() => {});
    try {
      const reply = await room.pi.prompt(notice);
      const posted = task !== undefined && isRealReply(reply) ? `${reply}\n\n${taskLink(task)}` : reply;
      if (isRealReply(reply)) {
        await this.mx.sendText(roomId, posted);
        if (push) void this.pusher.notify(push(reply));
        else this.pushChat(roomId, reply);
      } else console.log(`[neopoke:${roomId}] manager relayed nothing for a system notice; nothing posted`);
      room.recent = pushTurn(pushTurn(room.recent, { role: "user", text: notice }), { role: "assistant", text: reply });
      this.history.store.add(roomId, room.thread, "system", notice);
      this.history.store.add(roomId, room.thread, "assistant", posted);
    } catch (err) {
      console.error(`[neopoke:${roomId}] relay error:`, (err as Error).message);
      await this.mx.sendText(roomId, notice).catch(() => {}); // fall back to raw
    } finally {
      await this.mx.setTyping(roomId, false).catch(() => {});
    }
  }

  private async onTaskFinished(t: Task) {
    const room = this.room(t.room_id);
    this.history.store.add(
      t.room_id,
      room.thread,
      "worker",
      `Task #${t.id} (${t.status}): ${t.goal}\n\n${t.result ?? t.error ?? ""}`.trim(),
      t.id,
    );
    // Claude tasks report on the board and the app, not through neo's chat (Hanz's call,
    // 2026-10-06); only a question for him (onTaskBlocked) still goes through neo. The
    // history entry above lets neo answer if he asks about the task.
    if (t.kind === "durable") return;
    const artifactRoot = join(this.cfg.workspace, ".artifacts", `task-${t.id}`);
    let delivered = 0;
    const artifactErrors: string[] = [];
    const artifacts = await loadArtifacts(artifactRoot);
    try {
      for (const artifact of artifacts) {
        try {
          const provenance = artifact.artifactOnly
            ? undefined
            : [
                artifact.caption,
                artifact.sourceUrl ? `Source: ${artifact.sourceUrl}` : "",
                artifact.attribution ? `Attribution: ${artifact.attribution}` : "",
                artifact.verification ? `Verified: ${artifact.verification}` : "",
              ]
                .filter(Boolean)
                .join("\n");
          await this.mx.sendMedia(t.room_id, artifact.data, { name: artifact.name, mime: artifact.mime, caption: provenance });
          delivered++;
          this.recordArtifact(t.room_id, artifact.data, artifact.name, provenance);
        } catch (err) {
          artifactErrors.push((err as Error).message);
        }
      }
    } finally {
      await cleanupArtifacts(artifactRoot).catch(() => {});
    }
    // A successful image-retrieval task is complete when its requested images
    // arrive. Keep its worker report and provenance in history/manifests rather
    // than following the images with unsolicited explanatory chat.
    if (
      t.status === "done" &&
      artifacts.length > 0 &&
      delivered === artifacts.length &&
      artifacts.every((artifact) => artifact.artifactOnly)
    )
      return;
    const artifactNote =
      delivered || artifactErrors.length
        ? `\n\nArtifacts: ${delivered} delivered${artifactErrors.length ? `; ${artifactErrors.length} failed (${artifactErrors.join("; ").slice(0, 400)})` : ""}.`
        : "";
    const outcome =
      t.status === "awaiting"
        ? `: Claude finished its turn and is awaiting further instructions (window still open).\n\nClaude's report:\n${t.result ?? "(empty)"}`
        : t.status === "done"
          ? `finished.\n\nWorker report:\n${t.result ?? "(empty)"}`
          : t.status === "stopped"
            ? "was stopped."
            : `failed: ${t.error ?? "unknown error"}`;
    await this.relayToManager(
      t.room_id,
      `[system] Task #${t.id} ("${t.goal.slice(0, 120)}") ${outcome}${artifactNote}\n\n${RELAY_BRIEFLY}`,
      undefined,
      t.id,
    );
  }

  private async onTaskBlocked(t: Task, question: string) {
    await this.relayToManager(
      t.room_id,
      `[system] Task #${t.id} ("${t.goal.slice(0, 120)}") is blocked and asks: ${question}\n\nPut the question to Hanz in a sentence or two, keeping only what he needs to answer; a link to the task is added after your message. When he answers, pass it back with message_task(${t.id}, ...).`,
      // One notification that opens the task, in place of the chat one for neo's relay.
      (reply) => ({
        title: `Needs you: ${t.title ?? t.goal.slice(0, 60)}`,
        body: reply,
        thread: `task-${t.id}`,
        data: { task: t.id },
      }),
      t.id,
    );
  }

  shutdown() {
    this.scheduler.shutdown();
    this.scheduler.store.close();
    this.runner.shutdown();
    for (const r of this.rooms.values()) r.pi?.close();
    this.store.close();
    this.memory.store.close();
    this.history.store.close();
    this.settings.close();
  }

  private resetThread(room: Room) {
    room.pi?.close();
    room.pi = undefined;
    room.recent = [];
    room.thread = newThreadId();
  }

  private async freshDecision(roomId: string, room: Room, prompt: string): Promise<FreshDecision> {
    const policy = { ...DEFAULT_POLICY, idleMs: this.settings.get<number>("thread.idle_minutes") * 60_000 };
    const notices = this.notices.pending(roomId);
    const idle = idleDecision(room.pi !== undefined, room.lastActivity, Date.now(), policy, this.notices.lastAt(roomId));
    if (idle) return idle;
    if (room.recent.length === 0 && notices.length === 0) return { fresh: false, reason: "continue" };
    if (!this.jev.configured) return { fresh: false, reason: "jev-unavailable" };
    const state = { recent_turns: room.recent, recent_notices: notices.map((n) => n.text), prompt };
    try {
      const res = await this.jev.evaluate(state, SESSION_QUESTIONS);
      const d = topicDecision(res.answers, policy);
      this.decisions.record("daemon.session", state, SESSION_QUESTIONS, res, { fresh: d.fresh, reason: d.reason });
      return d;
    } catch (err) {
      console.error("[neopoke] session policy jev error:", (err as Error).message);
      return { fresh: false, reason: "jev-unavailable" };
    }
  }
}

/** pi returns "(no response)" / "(stopped)" placeholders when a turn yields no text; never show those. */
function isRealReply(s: string): boolean {
  const v = s.trim();
  return v.length > 0 && v !== "(no response)" && v !== "(stopped)";
}

const HERE = dirname(fileURLToPath(import.meta.url));
let threadSeq = 0;
function newThreadId(): string {
  return `${Date.now().toString(36)}-${(threadSeq++).toString(36)}`;
}
const PERSONA_FILE = join(HERE, "..", "..", "prompts", "neo.md");
const WORKER_FILE = join(HERE, "..", "..", "prompts", "worker.md");
const MANAGER_TOOLS_FILE = join(HERE, "..", "manager", "tools.ts");
const WORKER_TOOLS_FILE = join(HERE, "..", "worker", "tools.ts");

/** Live facts pi can't know on its own. Appended after the persona at session start. */
function sessionContext(roomId: string, cfg: DaemonConfig): string {
  const now = new Date();
  const et = now.toLocaleString("en-US", { timeZone: "America/Toronto", dateStyle: "full", timeStyle: "short" });
  return [
    "## Session context",
    `- Session started: ${et} (America/Toronto). Check the clock with bash if you need the current time later.`,
    `- Server: ${hostname()}. Workers' workspace: ${cfg.workspace}. System source: ${process.env.NEOPOKE_REPO ?? "/opt/neopoke"}.`,
    `- Matrix room: ${roomId}. Owner: ${cfg.owners.join(", ")}.`,
  ].join("\n");
}

loadNeopokeEnv();
const cfg = loadConfig();
const daemon = new Daemon(cfg);
daemon.start().catch((err) => {
  console.error("[neopoke] fatal:", err);
  process.exit(1);
});

for (const sig of ["SIGINT", "SIGTERM"] as const) {
  process.on(sig, () => {
    daemon.shutdown();
    process.exit(0);
  });
}
