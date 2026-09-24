import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { GoogleAuth } from "../src/google/auth.ts";

function secretsDir(): string {
  const dir = mkdtempSync(join(tmpdir(), "neo-google-auth-"));
  writeFileSync(join(dir, "google-client.json"), JSON.stringify({ installed: { client_id: "id", client_secret: "secret" } }));
  writeFileSync(
    join(dir, "google-token.json"),
    JSON.stringify({ refresh_token: "refresh", access_token: "access", expiry: Date.now() + 3_600_000 }),
  );
  return dir;
}

test("Google API retries transient 429 responses with bounded exponential backoff", async () => {
  let calls = 0;
  const delays: number[] = [];
  const auth = new GoogleAuth(secretsDir(), {
    retryBaseMs: 100,
    maxAttempts: 4,
    random: () => 0.5,
    sleep: async (ms) => void delays.push(ms),
    fetch: async () => {
      calls++;
      if (calls < 3) return Response.json({ error: { message: "Too many concurrent requests for user" } }, { status: 429 });
      return Response.json({ ok: true });
    },
  });

  assert.deepEqual(await auth.api("https://example.test"), { ok: true });
  assert.equal(calls, 3);
  assert.deepEqual(delays, [100, 200]);
});

test("Google API stops retrying 429 responses at the configured attempt bound", async () => {
  let calls = 0;
  const auth = new GoogleAuth(secretsDir(), {
    retryBaseMs: 0,
    maxAttempts: 3,
    sleep: async () => {},
    fetch: async () => {
      calls++;
      return Response.json({ error: { message: "still busy" } }, { status: 429 });
    },
  });

  await assert.rejects(() => auth.api("https://example.test"), /google api 429: still busy/);
  assert.equal(calls, 3);
});
