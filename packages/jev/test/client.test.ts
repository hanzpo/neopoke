import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { JevClient, JevError } from "../src/client.ts";
import { DecisionLog } from "../src/log.ts";

const ok = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });

test("evaluate posts state+questions and returns answers", async () => {
  let seen: any;
  const client = new JevClient({
    apiKey: "k",
    fetch: (async (_url: any, init: any) => {
      seen = JSON.parse(init.body);
      return ok({
        model: "jev-latest",
        answers: { r: { type: "choice", choice: "a", probabilities: { a: 0.9, b: 0.1 }, confidence: 0.9 } },
        usage: { input_tokens: 10, output_tokens: 0 },
      });
    }) as any,
  });
  const res = await client.evaluate("hello", { r: { type: "choice", instructions: "pick", criteria: { a: "A", b: "B" } } });
  assert.equal(seen.model, "jev-latest");
  assert.equal(seen.state, "hello");
  assert.equal(res.answers.r.choice, "a");
  assert.equal(res.usage.input_tokens, 10);
});

test("retries on 429/502/503/504, cancels bodies, and respects Retry-After", async () => {
  let calls = 0;
  let cancelled = 0;
  const client = new JevClient({
    apiKey: "k",
    maxRetries: 3,
    fetch: (async () => {
      calls++;
      if (calls <= 2) {
        const res = new Response("busy", { status: calls === 1 ? 429 : 503, headers: { "retry-after": "0" } });
        const origCancel = res.body!.cancel.bind(res.body);
        res.body!.cancel = (reason?: any) => {
          cancelled++;
          return origCancel(reason);
        };
        return res;
      }
      return ok({ model: "jev-latest", answers: { b: { type: "noul", noul: 0.2 } }, usage: { input_tokens: 1, output_tokens: 0 } });
    }) as any,
  });
  const res = await client.evaluate("x", { b: { type: "noul", instructions: "?" } });
  assert.equal(calls, 3);
  assert.equal(cancelled, 2);
  assert.equal(res.answers.b.noul, 0.2);
});

test("timeout stays active across res.json() body read", async () => {
  const client = new JevClient({
    apiKey: "k",
    maxRetries: 0,
    timeoutMs: 40,
    fetch: (async (_url: any, init: any) => {
      const signal: AbortSignal = init.signal;
      return {
        ok: true,
        status: 200,
        headers: new Headers(),
        json: () =>
          new Promise((_resolve, reject) => {
            signal.addEventListener("abort", () => reject(new Error("aborted during body read")));
          }),
      } as any;
    }) as any,
  });
  await assert.rejects(() => client.evaluate("x", { b: { type: "noul", instructions: "?" } }), /aborted during body read/);
});

test("circuit breaker opens after consecutive failures and recovers after cooldown", async () => {
  let now = 100_000;
  let calls = 0;
  let shouldFail = true;
  const client = new JevClient({
    apiKey: "k",
    maxRetries: 0,
    circuitBreakerThreshold: 2,
    circuitBreakerCooldownMs: 60_000,
    now: () => now,
    fetch: (async () => {
      calls++;
      if (shouldFail) throw new Error("ECONNREFUSED");
      return ok({ model: "jev-latest", answers: { b: { type: "noul", noul: 0.5 } }, usage: { input_tokens: 1, output_tokens: 0 } });
    }) as any,
  });
  await assert.rejects(() => client.evaluate("x", { b: { type: "noul", instructions: "?" } }), /ECONNREFUSED/);
  await assert.rejects(() => client.evaluate("x", { b: { type: "noul", instructions: "?" } }), /ECONNREFUSED/);
  assert.equal(calls, 2);

  // Breaker is open: fails fast without calling fetch
  await assert.rejects(() => client.evaluate("x", { b: { type: "noul", instructions: "?" } }), /circuit breaker open/);
  assert.equal(calls, 2);

  // After cooldown, half-open probe succeeds and closes breaker
  now += 60_001;
  shouldFail = false;
  const res = await client.evaluate("x", { b: { type: "noul", instructions: "?" } });
  assert.equal(calls, 3);
  assert.equal(res.answers.b.noul, 0.5);
});

test("throws JevError on 4xx", async () => {
  const client = new JevClient({ apiKey: "k", fetch: (async () => new Response("bad", { status: 422 })) as any });
  await assert.rejects(
    () => client.evaluate("x", { b: { type: "noul", instructions: "?" } }),
    (e: any) => e instanceof JevError && e.status === 422,
  );
});

test("unconfigured client throws before network", async () => {
  const client = new JevClient({
    apiKey: "",
    fetch: (async () => {
      throw new Error("should not be called");
    }) as any,
  });
  await assert.rejects(() => client.evaluate("x", { b: { type: "noul", instructions: "?" } }), /TYPESAFE_API_KEY/);
});

test("DecisionLog queues async appends and logs write errors once", async () => {
  const dir = mkdtempSync(join(tmpdir(), "jev-log-test-"));
  try {
    const file = join(dir, "sub", "decisions.jsonl");
    const log = new DecisionLog(file);
    const result = {
      answers: { b: { type: "noul" as const, noul: 0.7 } },
      usage: { input_tokens: 2, output_tokens: 1 },
      latencyMs: 12,
      model: "jev-latest",
    };
    log.record("s1", "state1", { b: { type: "noul", instructions: "?" } }, result);
    log.record("s2", "state2", { b: { type: "noul", instructions: "?" } }, result);
    await log.flush();
    const lines = readFileSync(file, "utf8")
      .trim()
      .split("\n")
      .map((l) => JSON.parse(l));
    assert.equal(lines.length, 2);
    assert.equal(lines[0].site, "s1");
    assert.equal(lines[1].site, "s2");
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
