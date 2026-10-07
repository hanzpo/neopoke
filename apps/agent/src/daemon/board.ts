/** Where the board lives, for links back into it from chat. */
export const BOARD_URL = process.env.NEOPOKE_BOARD_URL ?? "https://agents.hanzpo.com";

/** A markdown link that opens a task on the board (or in the iOS app, which catches it). */
export function taskLink(id: number, base = BOARD_URL): string {
  return `[Open task →](${base}/?task=${id})`;
}

// The agents board's API (agents.hanzpo.com). Listens on loopback; `tailscale serve`
// publishes it to the tailnet only, at https://neopoke.<tailnet>.ts.net. Every /api
// request carries a Google ID token for an allowed email. It also takes durable-task
// hook reports from the Mac, which has no loopback path to the daemon.
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { attachCommand, withPictures, type DurableTasks } from "../tasks/durable.ts";
import type { TaskRunner } from "../tasks/runner.ts";
import type { Task, TaskHost, TaskKind, TaskStore } from "../tasks/store.ts";
import type { GoogleIdVerifier } from "./google-id.ts";
import type { UsageService } from "./usage.ts";
import { DEVICE_PREFIX, type DeviceStore } from "./devices.ts";
import { BadImage, MAX_IMAGE_BYTES, MAX_IMAGES, type ChatMedia } from "./chat-media.ts";

export interface BoardDeps {
  store: TaskStore;
  runner: TaskRunner;
  durable: DurableTasks;
  verifier: GoogleIdVerifier;
  chooseKind: (goal: string, context?: string) => Promise<TaskKind>;
  /** Matrix room new board-created tasks report back to */
  defaultRoom: () => string | undefined;
  audit: (entry: Record<string, unknown>) => void;
  /** origins allowed to call the API from a browser */
  origins: string[];
  /** usage readings for the home page */
  usage?: UsageService;
  /** paired devices (the iOS app), which sign in with their own token */
  devices?: DeviceStore;
  /** talking to neo (the gatekeeper) from the board, in the same room as Matrix */
  chat?: BoardChat;
  /** where pictures sent to tasks are kept */
  pictures?: Pick<ChatMedia, "save" | "path">;
}

export interface BoardChat {
  /** a channel's recent turns; the main channel when `room` is missing or not a channel */
  turns(room?: string): {
    room: string | null;
    busy: boolean;
    turns: { id: number; role: string; text: string; ts: string; images?: string[] }[];
  };
  /** `images` are the raw bytes the app sent; the daemon checks and stores them */
  send(text: string, room?: string, images?: Buffer[]): Promise<void>;
  /** a stored chat picture by id */
  media(id: string): { mime: string; data: Buffer } | undefined;
  channels(): { id: string; name: string; kind: string; muted: boolean; busy: boolean; last: { role: string; text: string; ts: string } | null }[];
  mute(room: string, muted: boolean): boolean;
}

const pub = ({ hook_token: _secret, ...t }: Task) => ({ ...t, attach: t.kind === "durable" ? attachCommand(t) : null });

// Room for MAX_IMAGES pictures as base64 plus the text.
const MAX_BODY = Math.ceil((MAX_IMAGES * MAX_IMAGE_BYTES * 4) / 3) + 1024 * 1024;

class TooLarge extends Error {}

/** The `images` of a request body (base64, data URLs allowed) as bytes. Throws BadImage. */
function pictures(b: any): Buffer[] {
  const raw: unknown[] = Array.isArray(b.images) ? b.images : [];
  if (raw.length > MAX_IMAGES) throw new BadImage(`at most ${MAX_IMAGES} images per message`);
  if (raw.some((i) => typeof i !== "string")) throw new BadImage("images must be base64 strings");
  const out = (raw as string[]).map((i) => Buffer.from(i.replace(/^data:[^,]*,/, ""), "base64"));
  if (out.some((i) => i.length > MAX_IMAGE_BYTES)) throw new BadImage(`each image must be under ${MAX_IMAGE_BYTES / 1024 / 1024} MB`);
  return out;
}

async function body(req: IncomingMessage): Promise<any> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const c of req) {
    size += (c as Buffer).length;
    if (size > MAX_BODY) throw new TooLarge("request too large");
    chunks.push(c as Buffer);
  }
  const raw = Buffer.concat(chunks).toString("utf8");
  return raw ? JSON.parse(raw) : {};
}

export function startBoard(deps: BoardDeps, port: number): Promise<{ port: number; close: () => void }> {
  const server = createServer((req, res) => void handle(deps, req, res));
  return new Promise((resolve) =>
    server.listen(port, "127.0.0.1", () => resolve({ port: (server.address() as { port: number }).port, close: () => server.close() })),
  );
}

async function handle(deps: BoardDeps, req: IncomingMessage, res: ServerResponse) {
  const origin = String(req.headers.origin ?? "");
  const cors: Record<string, string> = deps.origins.includes(origin)
    ? {
        "access-control-allow-origin": origin,
        "access-control-allow-headers": "authorization, content-type",
        "access-control-allow-methods": "GET, POST, OPTIONS",
        // Chrome asks before a public page talks to a private (tailnet) address.
        "access-control-allow-private-network": "true",
        vary: "origin",
      }
    : {};
  const send = (status: number, data: unknown) => {
    res.writeHead(status, { "content-type": "application/json", ...cors });
    res.end(JSON.stringify(data));
  };
  try {
    if (req.method === "OPTIONS") {
      res.writeHead(204, cors);
      return res.end();
    }
    const url = new URL(req.url ?? "/", "http://localhost");
    const parts = url.pathname.split("/").filter(Boolean);

    if (req.method === "POST" && parts[0] === "durable" && parts[2] === "usage") {
      if (!deps.durable.authorize(Number(parts[1]), String(req.headers["x-neopoke-hook"] ?? "")))
        return send(401, { error: "unauthorized" });
      deps.usage?.reportClaude(await body(req).catch(() => ({})));
      return send(200, { ok: true });
    }
    if (req.method === "POST" && parts[0] === "durable" && parts[2] === "hook") {
      const ok = await deps.durable.hook(Number(parts[1]), String(req.headers["x-neopoke-hook"] ?? ""), await body(req).catch(() => ({})));
      return send(ok ? 200 : 401, ok ? { ok: true } : { error: "unauthorized" });
    }
    if (parts[0] !== "api") return send(404, { error: "not found" });

    const auth = String(req.headers.authorization ?? "");
    const bearer = auth.startsWith("Bearer ") ? auth.slice(7) : "";
    const device = bearer.startsWith(DEVICE_PREFIX) ? (deps.devices?.verify(bearer) ?? null) : null;
    const who = device ? { email: `device:${device.name}`, device: device.id } : bearer ? await deps.verifier.verify(bearer) : null;
    if (!who) return send(401, { error: "sign in with an allowed Google account" });
    if (req.method === "POST") deps.audit({ actor: `board:${who.email}`, method: req.method, path: url.pathname });

    if (parts[1] === "me") return send(200, who);
    if (parts[1] === "devices" && parts[2] === "push" && req.method === "POST" && deps.devices) {
      // The app registers its own APNs token, so it is tied to the device that sent it.
      if (!device) return send(403, { error: "only a paired device registers for push" });
      const b = await body(req);
      const token = String(b.token ?? "");
      if (!/^[0-9a-f]{32,200}$/i.test(token)) return send(400, { error: "token must be the hex APNs device token" });
      deps.devices.setPush(device.id, token.toLowerCase(), b.sandbox === true);
      return send(200, { ok: true });
    }
    if (parts[1] === "devices" && deps.devices) {
      // Pairing and revoking need a real Google sign-in, never another device token.
      if (device) return send(403, { error: "manage devices from the web board" });
      if (req.method === "GET") return send(200, deps.devices.list());
      if (req.method === "POST" && !parts[2]) {
        const b = await body(req);
        return send(201, deps.devices.pair(String(b.name ?? "device")));
      }
      if (req.method === "POST" && parts[3] === "revoke") return send(200, { ok: deps.devices.revoke(Number(parts[2])) });
    }
    if (parts[1] === "usage") return send(200, deps.usage ? await deps.usage.snapshot() : {});
    if (parts[1] === "channels" && deps.chat) {
      if (req.method === "GET" && !parts[2]) return send(200, deps.chat.channels());
      if (req.method === "POST" && parts[3] === "mute") {
        const b = await body(req);
        return send(200, { ok: deps.chat.mute(decodeURIComponent(parts[2]!), !!b.muted) });
      }
    }
    if (parts[1] === "chat" && deps.chat) {
      if (req.method === "GET" && parts[2] === "media") {
        const m = parts[3] ? deps.chat.media(decodeURIComponent(parts[3])) : undefined;
        if (!m) return send(404, { error: "not found" });
        res.writeHead(200, {
          "content-type": m.mime,
          "content-length": m.data.length,
          "cache-control": "private, max-age=31536000, immutable",
          "x-content-type-options": "nosniff",
          ...cors,
        });
        return res.end(m.data);
      }
      if (req.method === "GET") return send(200, deps.chat.turns(url.searchParams.get("room") ?? undefined));
      if (req.method === "POST") {
        const b = await body(req);
        const text = typeof b.text === "string" ? b.text.trim() : "";
        const images = pictures(b);
        if (!text && !images.length) return send(400, { error: "text or an image required" });
        if (!deps.defaultRoom()) return send(409, { error: "no chat room yet; message neo in Matrix once first" });
        await deps.chat.send(text, b.room ? String(b.room) : undefined, images.length ? images : undefined);
        return send(202, { ok: true });
      }
    }
    if (parts[1] !== "tasks") return send(404, { error: "not found" });
    if (parts[2] === "hide-finished" && req.method === "POST") {
      const b = await body(req);
      return send(200, { hidden: deps.store.hideFinished(b.kind === "durable" || b.kind === "ephemeral" ? b.kind : undefined) });
    }

    if (parts.length === 2 && req.method === "GET") return send(200, deps.store.recent(150).map(pub));
    if (parts.length === 2 && req.method === "POST") {
      const b = await body(req);
      const room = deps.defaultRoom();
      if (!b.goal) return send(400, { error: "goal required" });
      if (!room) return send(409, { error: "no chat room to report to yet; message neo once first" });
      const kind: TaskKind = b.kind === "durable" || b.kind === "ephemeral" ? b.kind : await deps.chooseKind(String(b.goal));
      const host: TaskHost | undefined = b.host === "mac" || b.host === "ec2" ? b.host : undefined;
      const t = deps.store.create(room, String(b.goal), b.context ? String(b.context) : undefined, { kind, host, cwd: b.cwd || undefined });
      if (kind === "durable") deps.durable.pump();
      else deps.runner.pump();
      return send(201, pub(deps.store.get(t.id)!));
    }

    const id = Number(parts[2]);
    const t = Number.isInteger(id) ? deps.store.get(id) : undefined;
    if (!t) return send(404, { error: "not found" });
    const durable = t.kind === "durable";
    const action = parts[3];

    if (req.method === "GET" && !action) return send(200, { ...pub(t), events: deps.store.events(id, 200) });
    if (req.method === "GET" && action === "transcript")
      return send(200, durable ? await deps.durable.transcript(id) : deps.store.log(id).map(withPictures));
    if (req.method === "GET" && action === "screen") {
      const pane = Number(url.searchParams.get("pane") ?? 0);
      return send(200, { screen: durable ? await deps.durable.capture(id, pane === 1 || pane === 2 ? pane : 0, 200) : "" });
    }
    if (req.method !== "POST") return send(405, { error: "method not allowed" });
    const b = await body(req);
    if (action === "message") {
      const text = typeof b.text === "string" ? b.text.trim() : "";
      const raw = pictures(b);
      if (!text && !raw.length) return send(400, { error: "text or an image required" });
      if (raw.length && !deps.pictures) return send(400, { error: "this daemon takes no pictures" });
      const saved = raw.map((r) => deps.pictures!.save(r)).map((p) => ({ ...p, path: deps.pictures!.path(p.id) }));
      return send(200, {
        message: durable ? await deps.durable.message(id, text, saved) : await deps.runner.message(id, text, saved),
      });
    }
    if (action === "hide") return send(200, { ok: deps.store.setHidden(id, b.hidden !== false) });
    if (action === "stop") return send(200, { message: durable ? await deps.durable.stop(id) : deps.runner.stop(id) });
    if (!durable) return send(400, { error: "only durable tasks have a terminal" });
    if (action === "shell")
      return b.command ? send(200, { message: await deps.durable.shell(id, String(b.command)) }) : send(400, { error: "command required" });
    if (action === "dev") return send(200, { message: await deps.durable.dev(id, b.command ? String(b.command) : null) });
    if (action === "close") return send(200, { message: await deps.durable.close(id) });
    return send(404, { error: "not found" });
  } catch (err) {
    if (err instanceof TooLarge) {
      send(413, { error: err.message });
      return void req.destroy();
    }
    if (err instanceof BadImage) return send(400, { error: err.message });
    send(500, { error: (err as Error).message });
  }
}
