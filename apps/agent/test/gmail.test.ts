import { test } from "node:test";
import assert from "node:assert/strict";
import { extractBody, buildRaw, htmlToText, summarize, decodeEntities, Gmail } from "../src/google/gmail.ts";
import type { GoogleAuth } from "../src/google/auth.ts";

test("decodeEntities handles named and numeric entities", () => {
  assert.equal(decodeEntities("don&#39;t &amp; won&#x27;t &#8217;"), "don't & won't ’");
});

const b64 = (s: string) => Buffer.from(s, "utf8").toString("base64url");

test("extractBody prefers text/plain over html and lists attachments", () => {
  const payload = {
    mimeType: "multipart/mixed",
    parts: [
      {
        mimeType: "multipart/alternative",
        parts: [
          { mimeType: "text/plain", body: { data: b64("hello\r\nplain") } },
          { mimeType: "text/html", body: { data: b64("<p>hello <b>html</b></p>") } },
        ],
      },
      { mimeType: "application/pdf", filename: "syllabus.pdf", body: { attachmentId: "x" } },
    ],
  };
  const r = extractBody(payload);
  assert.equal(r.body, "hello\nplain");
  assert.deepEqual(r.attachments, ["syllabus.pdf"]);
});

test("extractBody falls back to stripped html", () => {
  const r = extractBody({ mimeType: "text/html", body: { data: b64("<div>Hi<br>there &amp; you</div><style>x{}</style>") } });
  assert.equal(r.body, "Hi\nthere & you");
});

test("htmlToText collapses whitespace and entities", () => {
  assert.equal(htmlToText("<h1>T</h1>\n\n\n<p>a&nbsp;b</p>"), "T\n\na b");
});

test("buildRaw produces a threaded RFC2822 message", () => {
  const raw = Buffer.from(buildRaw({ to: "a@b.c", subject: "Re: hi\nx", body: "yo", inReplyTo: "<m1@x>" }), "base64url").toString("utf8");
  assert.match(raw, /^To: a@b\.c\r\nSubject: Re: hi x\r\nIn-Reply-To: <m1@x>\r\nReferences: <m1@x>\r\n/);
  assert.match(raw, /\r\n\r\nyo$/);
});

test("summarize reads headers, unread flag and Toronto date", () => {
  const s = summarize({
    id: "1",
    threadId: "t",
    internalDate: "1758470400000",
    labelIds: ["UNREAD", "INBOX"],
    snippet: "s",
    payload: {
      headers: [
        { name: "From", value: "X <x@y>" },
        { name: "Subject", value: "Sub" },
      ],
    },
  });
  assert.equal(s.from, "X <x@y>");
  assert.equal(s.subject, "Sub");
  assert.equal(s.unread, true);
  assert.match(s.date, /2025|2026/);
});

test("search bounds concurrent Gmail message detail requests", async () => {
  let active = 0;
  let peak = 0;
  const ids = Array.from({ length: 13 }, (_, i) => String(i));
  const auth = {
    async api(url: string) {
      if (url.includes("/messages?")) return { messages: ids.map((id) => ({ id })) };
      active++;
      peak = Math.max(peak, active);
      await new Promise((resolve) => setTimeout(resolve, 2));
      active--;
      const id = url.match(/\/messages\/(\d+)/)![1]!;
      return { id, threadId: `thread-${id}`, payload: { headers: [] } };
    },
  } as unknown as GoogleAuth;

  const messages = await new Gmail(auth).search("in:inbox", ids.length);
  assert.equal(messages.length, ids.length);
  assert.ok(peak <= 5, `expected at most five concurrent detail requests, saw ${peak}`);
  assert.ok(peak > 1, "detail requests should still run concurrently");
});
