import { test } from "node:test";
import assert from "node:assert/strict";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { JevClient, DecisionLog } from "@neopoke/jev";
import { COOLDOWN_MS, createRouter, runtimeNote, type RouterState } from "../src/index.ts";
import { loadModels } from "../src/models.ts";
import { cleanPrompt, recentTurns } from "../src/transcript.ts";
import type { Registry } from "../src/registry.ts";

function makeHarness(opts: {
  reg: Registry;
  initialModel?: { provider: string; id: string } | null;
  availableModels?: Record<string, boolean>;
  setModelResult?: boolean | ((model: { provider: string; id: string }) => boolean);
  jev?: JevClient;
  entries?: any[];
  branch?: any[];
  now?: () => number;
}) {
  const handlers = new Map<string, (...args: any[]) => any>();
  const commands = new Map<string, { handler: (args: string, ctx: any) => Promise<void> }>();
  const appended: { type: string; data: RouterState }[] = [];
  const notifications: { msg: string; level: string }[] = [];
  const statuses: string[] = [];
  const setModelCalls: string[] = [];
  let currentModel = opts.initialModel === undefined ? { provider: "p1", id: "m1" } : opts.initialModel;

  const ctx: any = {
    hasUI: true,
    get model() {
      return currentModel;
    },
    modelRegistry: {
      find(provider: string, id: string) {
        const key = `${provider}/${id}`;
        if (opts.availableModels && !opts.availableModels[key]) return undefined;
        return { provider, id };
      },
    },
    sessionManager: {
      getEntries: () => opts.entries ?? [],
      getBranch: () => opts.branch ?? [],
    },
    ui: {
      notify(msg: string, level: string) {
        notifications.push({ msg, level });
      },
      setStatus(_id: string, text: string) {
        statuses.push(text);
      },
    },
  };

  const pi: any = {
    on(event: string, fn: (...args: any[]) => any) {
      handlers.set(event, fn);
    },
    registerCommand(name: string, cmd: any) {
      commands.set(name, cmd);
    },
    appendEntry(type: string, data: RouterState) {
      // Snapshot so later mutations don't rewrite history
      appended.push({ type, data: structuredClone(data) });
    },
    async setModel(model: { provider: string; id: string }) {
      setModelCalls.push(`${model.provider}/${model.id}`);
      const ok = typeof opts.setModelResult === "function" ? opts.setModelResult(model) : (opts.setModelResult ?? true);
      if (ok) {
        currentModel = model;
        const onSelect = handlers.get("model_select");
        if (onSelect) await onSelect({ type: "model_select", model, source: "set" }, ctx);
      }
      return ok;
    },
    setThinkingLevel() {},
  };

  const log = new DecisionLog(join(tmpdir(), `neopoke-router-test-${Date.now()}.jsonl`));
  createRouter(pi, {
    jev: opts.jev ?? new JevClient({ apiKey: "" }),
    log,
    loadRegistry: () => opts.reg,
    now: opts.now,
  });

  return {
    ctx,
    appended,
    notifications,
    statuses,
    setModelCalls,
    setCurrentModel(m: { provider: string; id: string } | null) {
      currentModel = m;
    },
    lastState(): RouterState | undefined {
      return appended[appended.length - 1]?.data;
    },
    async emit(event: string, payload: any = {}) {
      const fn = handlers.get(event);
      assert.ok(fn, `no handler for ${event}`);
      return await fn(payload, ctx);
    },
    async runCommand(args: string) {
      const cmd = commands.get("router");
      assert.ok(cmd);
      await cmd.handler(args, ctx);
    },
  };
}

const twoProviderReg: Registry = {
  default: "a",
  source: "test",
  host: "ec2",
  providers: [
    { id: "a", kind: "pi", model: "p1/m1", criteria: "A" },
    { id: "b", kind: "pi", model: "p2/m2", criteria: "B" },
  ],
};

const singleProviderReg: Registry = {
  default: "gatekeeper",
  source: "test",
  host: "ec2",
  providers: [{ id: "gatekeeper", kind: "pi", model: "go/default", criteria: "all" }],
};

test("explicit RouterMode transitions: pin, /router auto off clears pin, manual model_select clears pin", async () => {
  const h = makeHarness({ reg: twoProviderReg, initialModel: { provider: "p1", id: "m1" } });
  await h.emit("session_start");

  await h.runCommand("pin b");
  assert.deepEqual(h.lastState()?.mode, { kind: "pinned", provider: "b" });
  assert.deepEqual(h.setModelCalls, ["p2/m2"]);

  // /router auto off clears any stale pin and transitions to manual
  await h.runCommand("auto off");
  assert.deepEqual(h.lastState()?.mode, { kind: "manual" });

  // Re-pin b, then user manually selects p1/m1 -> clears pin and switches to manual
  await h.runCommand("pin b");
  assert.deepEqual(h.lastState()?.mode, { kind: "pinned", provider: "b" });

  h.setCurrentModel({ provider: "p1", id: "m1" });
  await h.emit("model_select", { type: "model_select", model: { provider: "p1", id: "m1" }, source: "set" });
  assert.deepEqual(h.lastState()?.mode, { kind: "manual" });

  // /router auto on resumes auto
  await h.runCommand("auto on");
  assert.deepEqual(h.lastState()?.mode, { kind: "auto" });
});

test("cooldown excludes failed provider, updates state.last in 1-provider fallback, and recovers after TTL or success", async () => {
  let clock = 1_000_000;
  const jev = new JevClient({
    apiKey: "k",
    fetch: (async () =>
      new Response(
        JSON.stringify({
          model: "jev-latest",
          answers: {
            route: { type: "choice", choice: "a", probabilities: { a: 0.9, b: 0.1 }, confidence: 0.9 },
            new_task: { type: "noul", noul: 0.1 },
            background: { type: "noul", noul: 0.1 },
            complexity: { type: "score", score: 1, legend: {}, probabilities: { "1": 1 }, confidence: 0.9 },
          },
          usage: { input_tokens: 5, output_tokens: 1 },
        }),
        { status: 200, headers: { "content-type": "application/json" } },
      )) as any,
  });

  const h = makeHarness({ reg: twoProviderReg, initialModel: { provider: "p1", id: "m1" }, jev, now: () => clock });
  await h.emit("session_start");

  // Turn 1: routes to "a", then agent_end reports an error -> puts "a" into 5-minute cooldown
  await h.emit("before_agent_start", { systemPrompt: "sys", prompt: "hello" });
  assert.equal(h.lastState()?.last?.provider, "a");
  await h.emit("agent_end", { messages: [{ role: "assistant", stopReason: "error", provider: "p1", model: "m1" }] });
  assert.equal(h.lastState()?.cooldownUntil.a, clock + COOLDOWN_MS);

  // Turn 2: "a" is excluded, so 1-provider fallback picks "b" AND updates state.last to "b"
  await h.emit("before_agent_start", { systemPrompt: "sys", prompt: "try again" });
  assert.equal(h.lastState()?.last?.provider, "b");
  assert.equal(h.ctx.model.provider, "p2");

  // If "b" also fails transiently, cooldown applies to "b" (not stale "a")
  clock += 10_000;
  await h.emit("agent_end", { messages: [{ role: "assistant", stopReason: "error", provider: "p2", model: "m2" }] });
  assert.equal(h.lastState()?.cooldownUntil.b, clock + COOLDOWN_MS);

  // Advance past TTL -> both cooldowns expire and Jev routes to "a" again
  clock += COOLDOWN_MS + 1;
  await h.emit("before_agent_start", { systemPrompt: "sys", prompt: "recovered?" });
  assert.equal(h.lastState()?.last?.provider, "a");
  assert.deepEqual(h.lastState()?.cooldownUntil, {});

  // Manually mark "a" in cooldown and verify successful agent_end clears it
  await h.emit("agent_end", { messages: [{ role: "assistant", stopReason: "error", provider: "p1", model: "m1" }] });
  assert.ok(h.lastState()?.cooldownUntil.a);
  await h.emit("agent_end", { messages: [{ role: "assistant", stopReason: "stop", provider: "p1", model: "m1" }] });
  assert.equal(h.lastState()?.cooldownUntil.a, undefined);
});

test("applyProvider returning null sets cooldown on that provider", async () => {
  const clock = 5_000_000;
  const h = makeHarness({
    reg: twoProviderReg,
    initialModel: { provider: "p1", id: "m1" },
    setModelResult: false,
    now: () => clock,
  });
  await h.emit("session_start");
  await h.runCommand("pin b");
  assert.equal(h.lastState()?.cooldownUntil.b, clock + COOLDOWN_MS);
});

test("single-provider mode preserves explicit --model and does not overwrite on turn 1", async () => {
  const h = makeHarness({
    reg: singleProviderReg,
    initialModel: { provider: "go", id: "override-from-sqlite" },
  });
  await h.emit("session_start");
  const out = await h.emit("before_agent_start", { systemPrompt: "sys", prompt: "hi" });
  assert.deepEqual(h.setModelCalls, []);
  assert.equal(h.ctx.model.id, "override-from-sqlite");
  assert.match(out.systemPrompt, /go\/override-from-sqlite/);
});

test("NEOPOKE_MODEL_GATEKEEPER overrides gatekeeper role in loadModels", () => {
  const prev = process.env.NEOPOKE_MODEL_GATEKEEPER;
  try {
    process.env.NEOPOKE_MODEL_GATEKEEPER = "opencode-go/custom-gatekeeper";
    const m = loadModels();
    assert.equal(m.roles.gatekeeper, "opencode-go/custom-gatekeeper");
    assert.ok(m.sources.includes("env:NEOPOKE_MODEL_GATEKEEPER"));

    process.env.NEOPOKE_MODEL_GATEKEEPER = "invalid-no-slash";
    assert.throws(() => loadModels(), /NEOPOKE_MODEL_GATEKEEPER/);
  } finally {
    if (prev === undefined) delete process.env.NEOPOKE_MODEL_GATEKEEPER;
    else process.env.NEOPOKE_MODEL_GATEKEEPER = prev;
  }
});

test("cleanPrompt strips earlier conversation and memory blocks and caps length", () => {
  const raw =
    "[earlier conversation]\nold chat\n[/earlier conversation]\n\n[memory]\nfact 1\n[/memory]\n\nactual question " + "x".repeat(2000);
  const cleaned = cleanPrompt(raw, 1500);
  assert.ok(!cleaned.includes("old chat"));
  assert.ok(!cleaned.includes("fact 1"));
  assert.ok(cleaned.startsWith("actual question "));
  assert.equal(cleaned.length, 1500);
  assert.ok(cleaned.endsWith("…"));
});

test("recentTurns prioritizes user and assistant turns over tool results", () => {
  const msgs: any[] = [
    { role: "user", content: "u1" },
    { role: "assistant", content: [{ type: "text", text: "a1" }] },
    { role: "toolResult", content: [{ type: "text", text: "t1" }] },
    { role: "toolResult", content: [{ type: "text", text: "t2" }] },
    { role: "toolResult", content: [{ type: "text", text: "t3" }] },
    { role: "toolResult", content: [{ type: "text", text: "t4" }] },
    { role: "user", content: "u2" },
    { role: "assistant", content: [{ type: "text", text: "a2" }] },
  ];
  const turns = recentTurns(msgs, 4);
  assert.deepEqual(
    turns.map((t) => `${t.role}:${t.text}`),
    ["user:u1", "assistant:a1", "user:u2", "assistant:a2"],
  );
});

test("runtimeNote is idempotent and skipped for workers", () => {
  const prev = process.env.NEOPOKE_ROLE;
  try {
    delete process.env.NEOPOKE_ROLE;
    const once = runtimeNote("base prompt", "p1/m1");
    const twice = runtimeNote(once, "p2/m2");
    assert.equal(twice.match(/## Runtime/g)?.length, 1);
    assert.match(twice, /p2\/m2/);
    assert.ok(!twice.includes("p1/m1"));

    process.env.NEOPOKE_ROLE = "worker";
    assert.equal(runtimeNote("base prompt", "p1/m1"), "base prompt");
  } finally {
    if (prev === undefined) delete process.env.NEOPOKE_ROLE;
    else process.env.NEOPOKE_ROLE = prev;
  }
});
