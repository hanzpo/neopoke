import test from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { MatrixClient } from "../src/matrix/client.ts";

test("uploads media then sends an image event with caption and metadata", async () => {
  const seen: Array<{ url: string; body: Buffer; type?: string }> = [];
  const server = createServer((req, res) => {
    const chunks: Buffer[] = [];
    req.on("data", (x) => chunks.push(x));
    req.on("end", () => {
      seen.push({ url: req.url!, body: Buffer.concat(chunks), type: req.headers["content-type"] });
      res.setHeader("content-type", "application/json");
      res.end(req.url!.includes("/upload") ? JSON.stringify({ content_uri: "mxc://test/abc" }) : JSON.stringify({ event_id: "$event" }));
    });
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  try {
    const addr = server.address();
    if (!addr || typeof addr === "string") throw new Error("no address");
    const mx = new MatrixClient({ homeserver: `http://127.0.0.1:${addr.port}`, userId: "@neo:test", accessToken: "token" });
    assert.equal(
      await mx.sendMedia("!room:test", Buffer.from("png"), { name: "shot.png", mime: "image/png", caption: "Source: official" }),
      "$event",
    );
    assert.equal(seen.length, 2);
    assert.match(seen[0]!.url, /_matrix\/media\/v3\/upload/);
    assert.equal(seen[0]!.type, "image/png");
    const event = JSON.parse(seen[1]!.body.toString());
    assert.equal(event.msgtype, "m.image");
    assert.equal(event.url, "mxc://test/abc");
    assert.equal(event["org.matrix.msc1767.caption"], "Source: official");

    await mx.sendMedia("!room:test", Buffer.from("png"), { name: "picture.png", mime: "image/png" });
    const uncaptioned = JSON.parse(seen[3]!.body.toString());
    assert.equal(uncaptioned.body, "picture.png", "Matrix keeps its required filename fallback");
    assert.equal("org.matrix.msc1767.caption" in uncaptioned, false, "image-only delivery exposes no caption metadata");
  } finally {
    server.close();
  }
});
