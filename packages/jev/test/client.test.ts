import { test } from "node:test";
import assert from "node:assert/strict";
import { JevClient, JevError } from "../src/client.ts";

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

test("retries on 429 then succeeds", async () => {
  let calls = 0;
  const client = new JevClient({
    apiKey: "k",
    maxRetries: 2,
    fetch: (async () => {
      calls++;
      if (calls === 1) return new Response("slow down", { status: 429 });
      return ok({ model: "jev-latest", answers: { b: { type: "noul", noul: 0.2 } }, usage: { input_tokens: 1, output_tokens: 0 } });
    }) as any,
  });
  const res = await client.evaluate("x", { b: { type: "noul", instructions: "?" } });
  assert.equal(calls, 2);
  assert.equal(res.answers.b.noul, 0.2);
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
