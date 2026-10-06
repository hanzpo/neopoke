import test from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { imageCaption, MatrixClient, type RoomMessage } from "../src/matrix/client.ts";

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

test("pictures from Element: m.image events arrive with their mxc url and caption", async () => {
  const mx = new MatrixClient({ homeserver: "http://127.0.0.1:1", userId: "@neo:test", accessToken: "token" });
  const got: RoomMessage[] = [];
  mx.onMessage((m) => void got.push(m));
  const ev = (content: object, sender = "@hanz:test") => ({ type: "m.room.message", event_id: `$${got.length}`, sender, content });
  await (mx as any).handleJoined({
    rooms: {
      join: {
        "!r": {
          timeline: {
            events: [
              ev({ msgtype: "m.image", body: "IMG_1.jpg", url: "mxc://hs/a", info: { mimetype: "image/jpeg", size: 1234 } }),
              ev({ msgtype: "m.image", body: "what is this?", filename: "IMG_2.jpg", url: "mxc://hs/b" }),
              ev({ msgtype: "m.image", body: "encrypted, no url" }),
              ev({ msgtype: "m.image", body: "mine", url: "mxc://hs/c" }, "@neo:test"),
              ev({ msgtype: "m.file", body: "notes.pdf", url: "mxc://hs/d" }),
            ],
          },
        },
      },
    },
  });
  assert.equal(got.length, 2);
  assert.deepEqual(got[0]!.image, { url: "mxc://hs/a", mime: "image/jpeg", size: 1234 });
  assert.equal(got[0]!.body, "", "a bare file name is not a caption");
  assert.equal(got[1]!.body, "what is this?");
  assert.equal(imageCaption({ body: "x.png", filename: "x.png" }), "");
});

test("downloads media through the authenticated API, falling back to the legacy one", async () => {
  const urls: string[] = [];
  const server = createServer((req, res) => {
    urls.push(req.url!);
    if (req.url!.startsWith("/_matrix/client/v1/")) return void res.writeHead(404).end();
    res.end(Buffer.from("picture bytes"));
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  try {
    const addr = server.address();
    if (!addr || typeof addr === "string") throw new Error("no address");
    const mx = new MatrixClient({ homeserver: `http://127.0.0.1:${addr.port}`, userId: "@neo:test", accessToken: "token" });
    assert.equal((await mx.download("mxc://hs/abc", 1024)).toString(), "picture bytes");
    assert.deepEqual(urls, ["/_matrix/client/v1/media/download/hs/abc", "/_matrix/media/v3/download/hs/abc"]);
    await assert.rejects(mx.download("mxc://hs/abc", 4), /too large/);
    await assert.rejects(mx.download("https://evil/x", 1024), /not an mxc url/);
  } finally {
    server.close();
  }
});
