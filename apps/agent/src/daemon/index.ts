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
import { DEFAULT_POLICY, SESSION_QUESTIONS, idleDecision, topicDecision, pushTurn, type Turn, type FreshDecision } from "./session-policy.ts";
import { JevClient, DecisionLog } from "../../../../packages/jev/src/index.ts";
import { loadNeopokeEnv } from "../../../../packages/router/src/env.ts";

interface Room {
  pi?: PiRpc;
  busy: boolean;
  queue: RoomMessage[];
  warnedEncrypted: boolean;
  /** compact transcript of the current thread, for the session policy */
  recent: Turn[];
  lastActivity: number;
}

class Daemon {
  private cfg: DaemonConfig;
  private mx: MatrixClient;
  private rooms = new Map<string, Room>();
  private jev = new JevClient();
  private decisions = new DecisionLog(process.env.NEOPOKE_DECISIONS ?? join(process.env.HOME ?? "", ".neopoke", "decisions.jsonl"));

  constructor(cfg: DaemonConfig) {
    this.cfg = cfg;
    this.mx = new MatrixClient(cfg.matrix);
    mkdirSync(cfg.workspace, { recursive: true });
  }

  private room(roomId: string): Room {
    let r = this.rooms.get(roomId);
    if (!r) {
      r = { busy: false, queue: [], warnedEncrypted: false, recent: [], lastActivity: 0 };
      this.rooms.set(roomId, r);
    }
    return r;
  }

  private isOwner(mxid: string): boolean {
    return this.cfg.owners.includes(mxid);
  }

  async start() {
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

    // Announce readiness to owners who share a DM will happen when they message.
    await this.mx.start();
  }

  private async onMessage(m: RoomMessage) {
    if (!this.isOwner(m.sender)) return;
    const room = this.room(m.roomId);
    if (m.encrypted) {
      if (!room.warnedEncrypted) {
        room.warnedEncrypted = true;
        await this.mx.sendText(m.roomId, "This room is encrypted and I can't read it yet. Start an unencrypted room with me (in Element: New room, turn Encryption off) and invite me there.").catch(() => {});
      }
      return;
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
        await this.mx.markRead(roomId, m.eventId).catch(() => {});
        await this.handle(roomId, room, m);
      }
    } finally {
      room.busy = false;
    }
  }

  private async handle(roomId: string, room: Room, m: RoomMessage) {
    const body = m.body.trim();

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
    const decision = await this.freshDecision(room, body);
    if (decision.fresh) {
      console.log(`[neopoke:${roomId}] new thread (${decision.reason})`);
      this.resetThread(room);
    }
    room.lastActivity = Date.now();

    if (!room.pi) {
      room.pi = new PiRpc({
        cwd: this.cfg.workspace,
        sessionName: `matrix:${roomId.slice(0, 12)}`,
        systemPromptFile: PERSONA_FILE,
        contextText: sessionContext(roomId, this.cfg),
        onNotice: (t) => console.log(`[neopoke:${roomId}] ${t}`),
      });
    }

    await this.mx.setTyping(roomId, true).catch(() => {});
    const t0 = Date.now();
    try {
      const reply = await room.pi.prompt(body);
      await this.mx.sendText(roomId, reply);
      room.recent = pushTurn(pushTurn(room.recent, { role: "user", text: body }), { role: "assistant", text: reply });
      room.lastActivity = Date.now();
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
  private resetThread(room: Room) {
    room.pi?.close();
    room.pi = undefined;
    room.recent = [];
  }

  private async freshDecision(room: Room, prompt: string): Promise<FreshDecision> {
    const idle = idleDecision(room.pi !== undefined, room.lastActivity, Date.now(), DEFAULT_POLICY);
    if (idle) return idle;
    if (room.recent.length === 0) return { fresh: false, reason: "continue" };
    if (!this.jev.configured) return { fresh: false, reason: "jev-unavailable" };
    const state = { recent_turns: room.recent, prompt };
    try {
      const res = await this.jev.evaluate(state, SESSION_QUESTIONS);
      const d = topicDecision(res.answers, DEFAULT_POLICY);
      this.decisions.record("daemon.session", state, SESSION_QUESTIONS, res, { fresh: d.fresh, reason: d.reason });
      return d;
    } catch (err) {
      console.error("[neopoke] session policy jev error:", (err as Error).message);
      return { fresh: false, reason: "jev-unavailable" };
    }
  }
}

const PERSONA_FILE = join(dirname(fileURLToPath(import.meta.url)), "..", "..", "prompts", "neo.md");

/** Live facts pi can't know on its own. Appended after the persona at session start. */
function sessionContext(roomId: string, cfg: DaemonConfig): string {
  const now = new Date();
  const et = now.toLocaleString("en-US", { timeZone: "America/Toronto", dateStyle: "full", timeStyle: "short" });
  return [
    "## Session context",
    `- Session started: ${et} (America/Toronto). Check the clock with bash if you need the current time later.`,
    `- Server: ${hostname()}. Workspace (your cwd): ${cfg.workspace}. Your source: ~/neopoke.`,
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
  process.on(sig, () => process.exit(0));
}
