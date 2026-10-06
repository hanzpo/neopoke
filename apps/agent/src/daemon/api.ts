// Localhost HTTP API the manager's pi tools call into. Loopback only.
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { timingSafeEqual } from "node:crypto";

function safeEqual(a: string, b: string): boolean {
  const x = Buffer.from(a),
    y = Buffer.from(b);
  return x.length === y.length && timingSafeEqual(x, y);
}
import { TaskStore, type TaskHost, type TaskKind } from "../tasks/store.ts";
import { TaskRunner } from "../tasks/runner.ts";
import { attachCommand, type DurableTasks } from "../tasks/durable.ts";
import type { UsageService } from "./usage.ts";
import type { MemoryService } from "../memory/service.ts";
import type { HistoryService } from "../history/service.ts";
import type { SettingsStore } from "../settings/store.ts";
import type { Scheduler } from "../scheduler/service.ts";
import type { Gmail } from "../google/gmail.ts";
import type { GoogleAuth } from "../google/auth.ts";
import type { Calendar } from "../google/calendar.ts";
import type { SiteLogin } from "../sites/login.ts";

export interface ApiDeps {
  /** Bearer token required on every route except /health. Generated per daemon boot. */
  token: string;
  /** Audit sink for mutating calls (who/what/when). */
  audit: (entry: Record<string, unknown>) => void;
  store: TaskStore;
  runner: TaskRunner;
  durable: DurableTasks;
  usage: UsageService;
  /** Jev's pick when the caller does not say which kind a task is */
  chooseKind: (goal: string, context?: string) => Promise<TaskKind>;
  memory: MemoryService;
  history: HistoryService;
  settings: SettingsStore;
  scheduler: Scheduler;
  google: GoogleAuth;
  gmail: Gmail;
  calendar: Calendar;
  sites: SiteLogin;
  /** post an operator alert to the notify room */
  alert: (text: string) => void;
  /** post a notice into a room and record it for the manager */
  notify: (roomId: string, text: string, source?: string) => Promise<void>;
}

export function startApi(deps: ApiDeps, port: number): Promise<number> {
  const server = createServer((req, res) => void handle(deps, req, res));
  return new Promise((resolve) => {
    server.listen(port, "127.0.0.1", () => resolve((server.address() as { port: number }).port));
  });
}

async function readJson(req: IncomingMessage): Promise<any> {
  const chunks: Buffer[] = [];
  for await (const c of req) chunks.push(c as Buffer);
  const raw = Buffer.concat(chunks).toString("utf8");
  return raw ? JSON.parse(raw) : {};
}

/** A task as the manager may see it: never the hook token. */
function pub<T extends { hook_token?: string | null }>(t: T): Omit<T, "hook_token"> {
  const { hook_token: _secret, ...rest } = t;
  return rest;
}

function json(res: ServerResponse, status: number, body: unknown) {
  res.writeHead(status, { "content-type": "application/json" });
  res.end(JSON.stringify(body));
}

async function handle(deps: ApiDeps, req: IncomingMessage, res: ServerResponse) {
  const url = new URL(req.url ?? "/", "http://localhost");
  const parts = url.pathname.split("/").filter(Boolean);
  try {
    if (req.method === "GET" && url.pathname === "/health") return json(res, 200, { ok: true });
    // Claude Code hooks of a durable task. They hold only that task's token, never the API token.
    if (req.method === "POST" && parts[0] === "durable" && parts[2] === "usage") {
      if (!deps.durable.authorize(Number(parts[1]), String(req.headers["x-neopoke-hook"] ?? "")))
        return json(res, 401, { error: "unauthorized" });
      deps.usage.reportClaude(await readJson(req).catch(() => ({})));
      return json(res, 200, { ok: true });
    }
    if (req.method === "POST" && parts[0] === "durable" && parts[2] === "hook") {
      const ok = await deps.durable.hook(
        Number(parts[1]),
        String(req.headers["x-neopoke-hook"] ?? ""),
        await readJson(req).catch(() => ({})),
      );
      return json(res, ok ? 200 : 401, ok ? { ok: true } : { error: "unauthorized" });
    }
    const auth = req.headers.authorization ?? "";
    if (!auth.startsWith("Bearer ") || !safeEqual(auth.slice(7), deps.token)) return json(res, 401, { error: "unauthorized" });
    if (req.method !== "GET")
      deps.audit({
        actor: req.headers["x-neopoke-actor"] ?? "manager",
        method: req.method,
        path: url.pathname,
        room: req.headers["x-neopoke-room"] ?? null,
      });

    if (parts[0] === "tasks") {
      if (req.method === "POST" && parts.length === 1) {
        const b = await readJson(req);
        if (!b.roomId || !b.goal) return json(res, 400, { error: "roomId and goal required" });
        const context = b.context ? String(b.context) : undefined;
        const kind: TaskKind = b.kind === "durable" || b.kind === "ephemeral" ? b.kind : await deps.chooseKind(String(b.goal), context);
        const host: TaskHost | undefined = b.host === "mac" || b.host === "ec2" ? b.host : undefined;
        const t = deps.store.create(String(b.roomId), String(b.goal), context, { kind, host, cwd: b.cwd ? String(b.cwd) : undefined });
        if (kind === "durable") deps.durable.pump();
        else deps.runner.pump();
        const created = deps.store.get(t.id)!;
        return json(res, 201, kind === "durable" ? { ...pub(created), attach: attachCommand(created) } : pub(created));
      }
      if (req.method === "GET" && parts.length === 1) {
        const roomId = url.searchParams.get("roomId") ?? undefined;
        const active = url.searchParams.get("active") === "1";
        return json(res, 200, deps.store.list(roomId, active).map(pub));
      }
      const id = Number(parts[1]);
      if (!Number.isInteger(id)) return json(res, 404, { error: "not found" });
      if (req.method === "GET" && parts.length === 2) {
        const t = deps.store.get(id);
        if (!t) return json(res, 404, { error: "not found" });
        return json(res, 200, {
          ...pub(t),
          events: deps.store.events(id, 15),
          ...(t.kind === "durable" ? { attach: attachCommand(t) } : {}),
        });
      }
      const durable = deps.store.get(id)?.kind === "durable";
      if (req.method === "POST" && parts[2] === "stop")
        return json(res, 200, { message: durable ? await deps.durable.stop(id) : deps.runner.stop(id) });
      if (req.method === "POST" && parts[2] === "message") {
        const b = await readJson(req);
        if (!b.text) return json(res, 400, { error: "text required" });
        return json(res, 200, {
          message: durable ? await deps.durable.message(id, String(b.text)) : await deps.runner.message(id, String(b.text)),
        });
      }
      if (durable) {
        if (req.method === "POST" && parts[2] === "shell") {
          const b = await readJson(req);
          if (!b.command) return json(res, 400, { error: "command required" });
          return json(res, 200, { message: await deps.durable.shell(id, String(b.command)) });
        }
        if (req.method === "POST" && parts[2] === "dev") {
          const b = await readJson(req);
          return json(res, 200, { message: await deps.durable.dev(id, b.command ? String(b.command) : null) });
        }
        if (req.method === "POST" && parts[2] === "close") return json(res, 200, { message: await deps.durable.close(id) });
        if (req.method === "GET" && parts[2] === "screen") {
          const pane = Number(url.searchParams.get("pane") ?? 0);
          return json(res, 200, { screen: await deps.durable.capture(id, pane === 1 || pane === 2 ? pane : 0) });
        }
      }
    }
    if (parts[0] === "memory") {
      if (req.method === "POST" && parts.length === 1) {
        const b = await readJson(req);
        if (!b.text) return json(res, 400, { error: "text required" });
        const kind = ["preference", "fact", "goal", "ephemeral"].includes(b.kind) ? b.kind : "fact";
        return json(res, 201, await deps.memory.remember(String(b.text), kind, "tool"));
      }
      if (req.method === "GET" && parts.length === 1) {
        const q = url.searchParams.get("q");
        return json(res, 200, q ? deps.memory.store.search(q, 10) : deps.memory.store.live(30));
      }
      const id = Number(parts[1]);
      if (req.method === "POST" && parts[2] === "forget" && Number.isInteger(id)) {
        return json(res, 200, { forgotten: deps.memory.store.forget(id) });
      }
    }
    if (parts[0] === "schedules") {
      if (req.method === "GET" && parts.length === 1) return json(res, 200, deps.scheduler.store.list());
      if (req.method === "POST" && parts.length === 1) {
        const b = await readJson(req);
        return json(
          res,
          201,
          deps.scheduler.store.add({
            name: String(b.name ?? ""),
            expression: String(b.expression ?? ""),
            timezone: String(b.timezone ?? "UTC"),
            kind: b.kind,
            payload: JSON.stringify(b.payload ?? {}),
            roomId: String(b.roomId ?? ""),
            enabled: b.enabled,
            allowOverlap: b.allowOverlap,
            timeoutSeconds: b.timeoutSeconds,
          }),
        );
      }
      const id = Number(parts[1]);
      if (!Number.isInteger(id)) return json(res, 404, { error: "not found" });
      if (req.method === "GET" && parts[2] === "runs") return json(res, 200, deps.scheduler.store.history(id));
      if (req.method === "POST" && parts[2] === "run") return json(res, 202, await deps.scheduler.runNow(id));
      if (req.method === "POST" && (parts[2] === "enable" || parts[2] === "disable"))
        return json(res, 200, { updated: deps.scheduler.store.enable(id, parts[2] === "enable") });
      if (req.method === "DELETE" && parts.length === 2) return json(res, 200, { removed: deps.scheduler.store.remove(id) });
    }
    if (parts[0] === "history" && req.method === "GET") {
      const q = url.searchParams.get("q") ?? "";
      if (!q.trim()) return json(res, 400, { error: "q required" });
      const results = await deps.history.search(q);
      return json(res, 200, { count: results.length, text: deps.history.render(results) });
    }
    if (parts[0] === "email") {
      if (req.method === "GET" && parts[1] === "status") {
        // Files on disk are not a connection: a revoked or expired grant still has them.
        const error = deps.google.configured
          ? await deps.google.token().then(
              () => undefined,
              (e: Error) => e.message,
            )
          : "token files not installed";
        return json(res, 200, { connected: !error, scopes: deps.google.scopes(), ...(error ? { error } : {}) });
      }
      if (!deps.google.configured)
        return json(res, 503, { error: "email not connected: Hanz has to run the Google consent script on his laptop first" });
      if (req.method === "GET" && parts[1] === "search") {
        const q = url.searchParams.get("q") ?? "";
        return json(res, 200, await deps.gmail.search(q, Number(url.searchParams.get("max") ?? 10)));
      }
      if (req.method === "GET" && parts[1] === "messages" && parts[2]) return json(res, 200, await deps.gmail.read(parts[2]));
      if (req.method === "GET" && parts[1] === "threads" && parts[2]) return json(res, 200, await deps.gmail.thread(parts[2]));
      if (req.method === "POST" && parts[1] === "drafts") {
        const b = await readJson(req);
        if (!b.to || !b.body) return json(res, 400, { error: "to and body required" });
        return json(
          res,
          201,
          await deps.gmail.draft({
            to: String(b.to),
            cc: b.cc ? String(b.cc) : undefined,
            subject: String(b.subject ?? ""),
            body: String(b.body),
            replyToMessageId: b.replyToMessageId ? String(b.replyToMessageId) : undefined,
          }),
        );
      }
    }
    if (parts[0] === "calendar") {
      if (!deps.google.configured)
        return json(res, 503, { error: "calendar not connected: Hanz has to run the Google consent script on his laptop first" });
      if (req.method === "GET" && parts[1] === "events" && !parts[2]) {
        const now = new Date();
        const timeMin = url.searchParams.get("from") ?? now.toISOString();
        const timeMax = url.searchParams.get("to") ?? new Date(now.getTime() + 7 * 86400_000).toISOString();
        return json(
          res,
          200,
          await deps.calendar.list(timeMin, timeMax, url.searchParams.get("q") ?? undefined, Number(url.searchParams.get("max") ?? 50)),
        );
      }
      if (req.method === "GET" && parts[1] === "events" && parts[2]) return json(res, 200, await deps.calendar.get(parts[2]));
      if (req.method === "POST" && parts[1] === "events" && !parts[2]) {
        const b = await readJson(req);
        if (!b.summary || !b.start) return json(res, 400, { error: "summary and start required" });
        return json(res, 201, b.neoKey ? await deps.calendar.upsert(b) : await deps.calendar.create(b));
      }
      if (req.method === "PATCH" && parts[1] === "events" && parts[2])
        return json(res, 200, await deps.calendar.update(parts[2], await readJson(req)));
      if (req.method === "DELETE" && parts[1] === "events" && !parts[2] && url.searchParams.get("neoKey")) {
        const e = await deps.calendar.findByKey(url.searchParams.get("neoKey")!);
        if (!e) return json(res, 404, { error: "no event with that key" });
        await deps.calendar.remove(e.id);
        return json(res, 200, { removed: e.id });
      }
      if (req.method === "DELETE" && parts[1] === "events" && parts[2]) {
        await deps.calendar.remove(parts[2]);
        return json(res, 200, { removed: parts[2] });
      }
    }
    if (parts[0] === "notify" && req.method === "POST") {
      // Scheduled jobs post through here rather than straight to Matrix, so that what
      // Hanz sees and what the manager knows about cannot drift apart.
      const b = await readJson(req);
      if (!b.roomId || !b.text) return json(res, 400, { error: "roomId and text required" });
      await deps.notify(String(b.roomId), String(b.text), b.source ? String(b.source) : undefined);
      return json(res, 200, { posted: true });
    }
    if (parts[0] === "sites") {
      if (req.method === "GET" && parts.length === 1)
        return json(
          res,
          200,
          deps.sites.sites().map((s) => ({ ...s, credentials: deps.sites.hasCredentials(s.site) })),
        );
      if (req.method === "POST" && (parts[1] === "login" || parts[1] === "relogin")) {
        const b = await readJson(req);
        const key = String(b.site ?? b.host ?? "");
        if (!key) return json(res, 400, { error: "site or host required" });
        if (parts[1] === "relogin") {
          // fire-and-forget for the sidecar's keepalive; failures are alerted
          void deps.sites.login(key).then((r) => {
            if (!r.ok) deps.alert(`🔐 auto re-login failed: ${r.message}`);
          });
          return json(res, 202, { started: true });
        }
        const r = await deps.sites.login(key);
        const unconfigured = !r.ok && r.message.startsWith("no login configured");
        return json(res, r.ok ? 200 : unconfigured ? 404 : 502, r);
      }
    }
    if (parts[0] === "settings") {
      if (req.method === "GET" && parts.length === 1) return json(res, 200, deps.settings.list());
      const key = parts.slice(1).join("/");
      if (!key) return json(res, 400, { error: "key required" });
      if (req.method === "PUT") {
        const b = await readJson(req);
        try {
          return json(res, 200, { key, value: deps.settings.set(key, b.value) });
        } catch (err) {
          return json(res, 400, { error: (err as Error).message });
        }
      }
      if (req.method === "DELETE") return json(res, 200, { key, reset: deps.settings.reset(key) });
      if (req.method === "GET") return json(res, 200, { key, value: deps.settings.get(key) });
    }
    json(res, 404, { error: "not found" });
  } catch (err) {
    const status = typeof (err as { status?: unknown }).status === "number" ? (err as { status: number }).status : 500;
    json(res, status, { error: (err as Error).message });
  }
}
