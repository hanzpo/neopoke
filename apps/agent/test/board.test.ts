import { test } from "node:test";
import assert from "node:assert/strict";
import { createSign, generateKeyPairSync } from "node:crypto";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { GoogleIdVerifier } from "../src/daemon/google-id.ts";
import { startBoard, taskLink } from "../src/daemon/board.ts";
import { parseTranscript, type DurableTasks } from "../src/tasks/durable.ts";
import { TaskStore } from "../src/tasks/store.ts";
import { BadImage, ChatMedia } from "../src/daemon/chat-media.ts";
import type { TaskRunner } from "../src/tasks/runner.ts";

const { publicKey, privateKey } = generateKeyPairSync("rsa", { modulusLength: 2048 });
const jwk = { ...publicKey.export({ format: "jwk" }), kid: "k1", alg: "RS256", use: "sig" };
const certs = (async () => new Response(JSON.stringify({ keys: [jwk] }))) as typeof fetch;
const NOW = 1_800_000_000_000;
// A 1x1 transparent PNG.
const PNG = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=", "base64");

function jwt(claims: Record<string, unknown>, kid = "k1") {
  const b = (o: object) => Buffer.from(JSON.stringify(o)).toString("base64url");
  const head = `${b({ alg: "RS256", kid })}.${b(claims)}`;
  return `${head}.${createSign("RSA-SHA256").update(head).sign(privateKey).toString("base64url")}`;
}
const good = { iss: "https://accounts.google.com", aud: "cid", exp: NOW / 1000 + 600, email: "Hanz@Example.com", email_verified: true };

test("google id tokens: signature, audience, expiry, email allowlist", async () => {
  const v = new GoogleIdVerifier("cid", ["hanz@example.com"], certs, () => NOW);
  assert.equal((await v.verify(jwt(good)))?.email, "Hanz@Example.com");
  assert.equal(await v.verify(jwt({ ...good, aud: "other" })), null);
  assert.equal(await v.verify(jwt({ ...good, exp: NOW / 1000 - 3600 })), null);
  assert.equal(await v.verify(jwt({ ...good, email: "someone@else.com" })), null);
  assert.equal(await v.verify(jwt({ ...good, email_verified: false })), null);
  const t = jwt(good);
  assert.equal(await v.verify(t.slice(0, -4) + "AAAA"), null, "tampered signature");
});

test("transcript: messages, tool calls and results, skipping meta lines", () => {
  const lines = [
    { type: "user", timestamp: "t1", message: { role: "user", content: "fix it" } },
    {
      type: "assistant",
      timestamp: "t2",
      message: {
        model: "claude-opus-5-5",
        content: [
          { type: "text", text: "On it." },
          { type: "tool_use", name: "Bash", input: { command: "ls" } },
        ],
      },
    },
    { type: "user", timestamp: "t3", message: { content: [{ type: "tool_result", content: [{ type: "text", text: "a.ts" }] }] } },
    { type: "user", isMeta: true, message: { content: "<system>" } },
    { type: "assistant", message: { model: "<synthetic>", content: [{ type: "text", text: "No response requested." }] } },
    { type: "summary", summary: "x" },
  ];
  const out = parseTranscript(lines.map((l) => JSON.stringify(l)).join("\n") + "\nnot json\n");
  assert.deepEqual(
    out.map((e) => [e.role, e.kind, e.text]),
    [
      ["user", "text", "fix it"],
      ["assistant", "text", "On it."],
      ["assistant", "tool", 'Bash {"command":"ls"}'],
      ["user", "result", "a.ts"],
      ["assistant", "text", "No response requested."],
    ],
  );
  assert.deepEqual(
    out.map((e) => e.model),
    [undefined, "claude-opus-5-5", "claude-opus-5-5", undefined, undefined],
    "real models ride on assistant entries; synthetic ones don't",
  );
});

test("board api: needs a valid sign-in, lists tasks without hook tokens, answers CORS", async () => {
  const store = new TaskStore(":memory:");
  const t = store.create("!r", "g", undefined, { kind: "durable" });
  store.setDurable(t.id, { hook_token: "secret", tmux: "@1" });
  const hooks: number[] = [];
  const sent: string[] = [];
  const mutes: string[] = [];
  const media = new ChatMedia(mkdtempSync(join(tmpdir(), "media-")));
  const pics: string[] = [];
  const steered: string[][] = [];
  const durable = {
    hook: async (id: number, tok: string) => (hooks.push(id), tok === "secret"),
    message: async (_id: number, text: string, pics: { path: string }[] = []) => (steered.push([text, ...pics.map((p) => p.path)]), "sent"),
  } as unknown as DurableTasks;
  const { port, close } = await startBoard(
    {
      store,
      runner: {} as TaskRunner,
      durable,
      verifier: new GoogleIdVerifier("cid", ["hanz@example.com"], certs, () => NOW),
      chooseKind: async () => "ephemeral",
      defaultRoom: () => "!r",
      audit: () => {},
      origins: ["https://agents.hanzpo.com"],
      pictures: media,
      chat: {
        turns: (room) => ({ room: room ?? "!r", busy: sent.length > 0, turns: sent.map((text, i) => ({ id: i, role: "user", text, ts: "t" })) }),
        send: async (text, room, images) => {
          for (const b of images ?? []) pics.push(media.save(b).id);
          sent.push(room ? `${room}: ${text}` : text);
        },
        media: (id) => media.read(id),
        channels: () => [{ id: "!r", name: "neo", kind: "main", muted: false, busy: false, last: null }],
        mute: (room, muted) => (mutes.push(`${room}=${muted}`), room === "!jobs"),
      },
    },
    0,
  );
  const base = `http://127.0.0.1:${port}`;
  assert.equal((await fetch(`${base}/api/tasks`)).status, 401);
  const auth = { authorization: `Bearer ${jwt(good)}`, origin: "https://agents.hanzpo.com" };
  const res = await fetch(`${base}/api/tasks`, { headers: auth });
  assert.equal(res.status, 200);
  assert.equal(res.headers.get("access-control-allow-origin"), "https://agents.hanzpo.com");
  const list = (await res.json()) as any[];
  assert.equal(list[0].id, t.id);
  assert.equal("hook_token" in list[0], false);
  assert.match(list[0].attach, /tmux attach/);
  const pre = await fetch(`${base}/api/tasks`, { method: "OPTIONS", headers: { origin: "https://agents.hanzpo.com" } });
  assert.equal(pre.headers.get("access-control-allow-private-network"), "true");
  assert.equal(
    (await fetch(`${base}/api/tasks`, { method: "OPTIONS", headers: { origin: "https://evil.example" } })).headers.get(
      "access-control-allow-origin",
    ),
    null,
  );
  const msg = await fetch(`${base}/api/tasks/${t.id}/message`, {
    method: "POST",
    headers: { ...auth, "content-type": "application/json" },
    body: JSON.stringify({ text: "hi" }),
  });
  assert.deepEqual(await msg.json(), { message: "sent" });
  const hook = await fetch(`${base}/durable/${t.id}/hook`, { method: "POST", headers: { "x-neopoke-hook": "secret" }, body: "{}" });
  assert.equal(hook.status, 200, "Mac hooks come in without a Google token");
  const post = await fetch(`${base}/api/chat`, {
    method: "POST",
    headers: { ...auth, "content-type": "application/json" },
    body: JSON.stringify({ text: "  what's running?  " }),
  });
  assert.equal(post.status, 202);
  assert.deepEqual(sent, ["what's running?"]);
  const chat = (await (await fetch(`${base}/api/chat`, { headers: auth })).json()) as any;
  assert.equal(chat.busy, true);
  assert.equal(chat.turns[0].text, "what's running?");
  // Channels: a room picks the conversation; muting goes through by room id.
  await fetch(`${base}/api/chat`, { method: "POST", headers: { ...auth, "content-type": "application/json" }, body: JSON.stringify({ text: "skip it", room: "!jobs" }) });
  assert.equal(sent[1], "!jobs: skip it");
  assert.equal(((await (await fetch(`${base}/api/chat?room=!jobs`, { headers: auth })).json()) as any).room, "!jobs");
  assert.equal(((await (await fetch(`${base}/api/channels`, { headers: auth })).json()) as any)[0].kind, "main");
  const mute = await fetch(`${base}/api/channels/${encodeURIComponent("!jobs")}/mute`, { method: "POST", headers: { ...auth, "content-type": "application/json" }, body: JSON.stringify({ muted: true }) });
  assert.deepEqual(await mute.json(), { ok: true });
  assert.deepEqual(mutes, ["!jobs=true"]);
  // Pictures: base64 in, checked by their bytes, served back by id.
  const say = (b: object) => fetch(`${base}/api/chat`, { method: "POST", headers: { ...auth, "content-type": "application/json" }, body: JSON.stringify(b) });
  assert.equal((await say({ images: [`data:image/png;base64,${PNG.toString("base64")}`] })).status, 202);
  assert.equal(sent.at(-1), "", "a picture needs no words");
  assert.equal(pics.length, 1);
  const img = await fetch(`${base}/api/chat/media/${pics[0]}`, { headers: auth });
  assert.equal(img.headers.get("content-type"), "image/png");
  assert.deepEqual(Buffer.from(await img.arrayBuffer()), PNG);
  assert.equal((await fetch(`${base}/api/chat/media/${pics[0]}`)).status, 401, "pictures need a sign-in too");
  const escaped = pics[0]!.replace(/[^a-z0-9]/gi, (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`);
  assert.equal((await fetch(`${base}/api/chat/media/${escaped}`, { headers: auth })).status, 200, "the iOS app escapes every non-alphanumeric");
  assert.equal((await fetch(`${base}/api/chat/media/..%2F..%2Fneopoke.db`, { headers: auth })).status, 404);
  const svg = await say({ images: [Buffer.from("<svg onload=alert(1)></svg>").toString("base64")] });
  assert.equal(svg.status, 400, "no SVG: it could run script in the board");
  assert.equal((await say({ images: Array(5).fill(PNG.toString("base64")) })).status, 400);
  assert.equal((await say({ text: " " })).status, 400);
  // A picture for a Claude task: kept by the daemon, handed over by path.
  const toClaude = await fetch(`${base}/api/tasks/${t.id}/message`, {
    method: "POST",
    headers: { ...auth, "content-type": "application/json" },
    body: JSON.stringify({ text: "this one", images: [PNG.toString("base64")] }),
  });
  assert.equal(toClaude.status, 200);
  const [text, path] = steered.at(-1)!;
  assert.equal(text, "this one");
  assert.match(path!, /chat-media\/[0-9a-f-]{36}\.png$/);
  close();
});

test("chat media: raster pictures only, stored under the workspace", () => {
  const ws = mkdtempSync(join(tmpdir(), "media-"));
  const m = new ChatMedia(ws);
  const saved = m.save(PNG);
  assert.match(saved.id, /\.png$/);
  assert.equal(m.path(saved.id), join(ws, "chat-media", saved.id));
  assert.equal(m.read(saved.id)?.mime, "image/png");
  assert.equal(m.read("../x.png"), undefined);
  assert.throws(() => m.save(Buffer.from("hello")), BadImage);
  assert.throws(() => m.save(Buffer.alloc(0)), BadImage);
});

test("usage: keeps Claude's status-line limits, fetches Go's with the pi key", async () => {
  const { mkdtempSync, writeFileSync, mkdirSync } = await import("node:fs");
  const { join } = await import("node:path");
  const { tmpdir } = await import("node:os");
  const { UsageService } = await import("../src/daemon/usage.ts");
  const home = mkdtempSync(join(tmpdir(), "usage-"));
  mkdirSync(join(home, "pi"));
  writeFileSync(join(home, "pi", "auth.json"), JSON.stringify({ "opencode-go": { type: "api_key", key: "k1" } }));
  const prev = { dir: process.env.PI_CODING_AGENT_DIR, key: process.env.OPENCODE_API_KEY };
  process.env.PI_CODING_AGENT_DIR = join(home, "pi");
  delete process.env.OPENCODE_API_KEY;
  let auth = "";
  const fake = (async (_url: string, init: RequestInit) => {
    auth = String((init.headers as Record<string, string>).authorization);
    return new Response(JSON.stringify({ usage: { rolling: { status: "ok", percent: 12, resetsAt: "x" } } }));
  }) as unknown as typeof fetch;
  const u = new UsageService(home, fake);
  u.reportClaude({ rate_limits: { five_hour: { used_percentage: 40, resets_at: 1 }, seven_day: { used_percentage: "bad" } } });
  const snap = await u.snapshot();
  assert.equal(snap.claude?.five_hour?.used_percentage, 40);
  assert.equal(snap.claude?.seven_day, undefined);
  assert.equal(snap.go?.rolling?.percent, 12);
  assert.equal(auth, "Bearer k1");
  assert.equal((await new UsageService(home, fake).snapshot()).claude?.five_hour?.used_percentage, 40, "survives a restart");
  process.env.PI_CODING_AGENT_DIR = prev.dir;
  if (prev.key) process.env.OPENCODE_API_KEY = prev.key;
});

test("devices: paired with a Google sign-in, then sign in with their own token, revocable", async () => {
  const { DeviceStore } = await import("../src/daemon/devices.ts");
  const devices = new DeviceStore(":memory:");
  const store = new TaskStore(":memory:");
  const { port, close } = await startBoard(
    {
      store,
      runner: {} as TaskRunner,
      durable: {} as DurableTasks,
      verifier: new GoogleIdVerifier("cid", ["hanz@example.com"], certs, () => NOW),
      chooseKind: async () => "ephemeral",
      defaultRoom: () => "!r",
      audit: () => {},
      origins: [],
      devices,
    },
    0,
  );
  const base = `http://127.0.0.1:${port}`;
  const google = { authorization: `Bearer ${jwt(good)}`, "content-type": "application/json" };
  const paired = (await (
    await fetch(`${base}/api/devices`, { method: "POST", headers: google, body: JSON.stringify({ name: "iPhone" }) })
  ).json()) as any;
  assert.match(paired.token, /^dev_/);
  const asDevice = { authorization: `Bearer ${paired.token}` };
  assert.equal((await fetch(`${base}/api/tasks`, { headers: asDevice })).status, 200);
  assert.equal(
    (await fetch(`${base}/api/devices`, { method: "POST", headers: asDevice, body: "{}" })).status,
    403,
    "a device cannot mint devices",
  );
  await fetch(`${base}/api/devices/${paired.id}/revoke`, { method: "POST", headers: google, body: "{}" });
  assert.equal((await fetch(`${base}/api/tasks`, { headers: asDevice })).status, 401, "revoked");
  assert.equal((await fetch(`${base}/api/tasks`, { headers: { authorization: "Bearer dev_made_up" } })).status, 401);
  close();
});

test("push: only a paired device registers its APNs token; dead tokens are dropped", async () => {
  const { DeviceStore } = await import("../src/daemon/devices.ts");
  const { Pusher } = await import("../src/daemon/push.ts");
  const devices = new DeviceStore(":memory:");
  const { port, close } = await startBoard(
    {
      store: new TaskStore(":memory:"),
      runner: {} as TaskRunner,
      durable: {} as DurableTasks,
      verifier: new GoogleIdVerifier("cid", ["hanz@example.com"], certs, () => NOW),
      chooseKind: async () => "ephemeral",
      defaultRoom: () => "!r",
      audit: () => {},
      origins: [],
      devices,
    },
    0,
  );
  const base = `http://127.0.0.1:${port}`;
  const phone = devices.pair("iPhone");
  const old = devices.pair("old iPhone");
  const register = (bearer: string, b: unknown) =>
    fetch(`${base}/api/devices/push`, { method: "POST", headers: { authorization: `Bearer ${bearer}` }, body: JSON.stringify(b) });
  const tok = "ab".repeat(32);
  assert.equal((await register(jwt(good), { token: tok })).status, 403, "a Google sign-in has no device to push to");
  assert.equal((await register(phone.token, { token: "not hex" })).status, 400);
  assert.equal((await register(old.token, { token: tok, sandbox: true })).status, 200);
  assert.equal((await register(phone.token, { token: tok.toUpperCase(), sandbox: true })).status, 200);
  assert.deepEqual(devices.pushTargets(), [{ id: phone.id, token: tok, sandbox: true }], "a reused token moves to the new device");
  close();

  const sent: string[] = [];
  const pusher = new Pusher({ send: async (to) => (sent.push(to.token), { status: 410, reason: "Unregistered" }) }, () => devices);
  await pusher.notify({ title: "neo", body: "x".repeat(500) });
  assert.deepEqual(sent, [tok]);
  assert.deepEqual(devices.pushTargets(), [], "unregistered token cleared");
  await new Pusher(null, () => devices).notify({ title: "neo", body: "off" }); // no config: a no-op
});

test("task links open the task on the board", () => {
  assert.equal(taskLink(66, "https://agents.example"), "[Open task →](https://agents.example/?task=66)");
});
