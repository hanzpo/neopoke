import test from "node:test";
import assert from "node:assert/strict";
import { createServer, type Server } from "node:http";
import { MatrixClient } from "../src/matrix/client.ts";

/** A homeserver that answers with a scripted sequence of statuses, then 200s. */
async function fakeHomeserver(statuses: number[]) {
  const hits: string[] = [];
  let i = 0;
  const server: Server = createServer((req, res) => {
    hits.push(req.url!);
    const status = statuses[i++] ?? 200;
    res.statusCode = status;
    res.setHeader("content-type", "application/json");
    if (status === 429) return res.end(JSON.stringify({ errcode: "M_LIMIT_EXCEEDED", retry_after_ms: 1 }));
    if (status >= 400) return res.end(JSON.stringify({ errcode: "M_FORBIDDEN", error: "nope" }));
    res.end(JSON.stringify({ event_id: "$ok" }));
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const addr = server.address();
  if (!addr || typeof addr === "string") throw new Error("no address");
  const client = new MatrixClient({ homeserver: `http://127.0.0.1:${addr.port}`, userId: "@neo:test", accessToken: "t", retryBaseMs: 1 });
  return { client, hits, close: () => new Promise<void>((r) => server.close(() => r())) };
}

test("a rate limit is waited out and the send succeeds", async () => {
  const hs = await fakeHomeserver([429, 200]);
  try {
    assert.equal(await hs.client.sendText("!room:test", "hi"), "$ok");
    assert.equal(hs.hits.length, 2, "should have retried once after the 429");
  } finally {
    await hs.close();
  }
});

test("a server error is retried", async () => {
  const hs = await fakeHomeserver([502, 200]);
  try {
    assert.equal(await hs.client.sendText("!room:test", "hi"), "$ok");
    assert.equal(hs.hits.length, 2);
  } finally {
    await hs.close();
  }
});

test("a client error is a real error and is not retried", async () => {
  const hs = await fakeHomeserver([403]);
  try {
    await assert.rejects(() => hs.client.sendText("!room:test", "hi"), /403/);
    assert.equal(hs.hits.length, 1, "4xx other than 429 must not be retried");
  } finally {
    await hs.close();
  }
});

test("an unreachable homeserver fails after retries instead of hanging", async () => {
  // Nothing is listening on this port, so every attempt is a connection error.
  const client = new MatrixClient({ homeserver: "http://127.0.0.1:9", userId: "@neo:test", accessToken: "t", retryBaseMs: 1 });
  await assert.rejects(() => client.sendText("!room:test", "hi"), /failed after retries/);
});
