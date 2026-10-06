import { test } from "node:test";
import assert from "node:assert/strict";
import { createSign, generateKeyPairSync } from "node:crypto";
import { GoogleIdVerifier } from "../src/daemon/google-id.ts";
import { startBoard } from "../src/daemon/board.ts";
import { parseTranscript, type DurableTasks } from "../src/tasks/durable.ts";
import { TaskStore } from "../src/tasks/store.ts";
import type { TaskRunner } from "../src/tasks/runner.ts";

const { publicKey, privateKey } = generateKeyPairSync("rsa", { modulusLength: 2048 });
const jwk = { ...publicKey.export({ format: "jwk" }), kid: "k1", alg: "RS256", use: "sig" };
const certs = (async () => new Response(JSON.stringify({ keys: [jwk] }))) as typeof fetch;
const NOW = 1_800_000_000_000;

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
        content: [
          { type: "text", text: "On it." },
          { type: "tool_use", name: "Bash", input: { command: "ls" } },
        ],
      },
    },
    { type: "user", timestamp: "t3", message: { content: [{ type: "tool_result", content: [{ type: "text", text: "a.ts" }] }] } },
    { type: "user", isMeta: true, message: { content: "<system>" } },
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
    ],
  );
});

test("board api: needs a valid sign-in, lists tasks without hook tokens, answers CORS", async () => {
  const store = new TaskStore(":memory:");
  const t = store.create("!r", "g", undefined, { kind: "durable" });
  store.setDurable(t.id, { hook_token: "secret", tmux: "@1" });
  const hooks: number[] = [];
  const sent: string[] = [];
  const durable = {
    hook: async (id: number, tok: string) => (hooks.push(id), tok === "secret"),
    message: async () => "sent",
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
      chat: {
        turns: () => ({ room: "!r", busy: sent.length > 0, turns: sent.map((text, i) => ({ id: i, role: "user", text, ts: "t" })) }),
        send: async (text) => void sent.push(text),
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
  close();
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
