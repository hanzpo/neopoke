import assert from "node:assert/strict";
import test from "node:test";
import { ChannelStore, ensureChannels } from "../src/daemon/channels.ts";

function fakeSettings(init: Record<string, string>) {
  const s = { ...init };
  return { get: <T>(k: string) => (s[k] ?? "") as T, set: (k: string, v: unknown) => ((s[k] = String(v)), v), s };
}

test("channels: register main and existing feeds, create the rest, once", async () => {
  const store = new ChannelStore(":memory:");
  const settings = fakeSettings({ "swejobs.room": "!jobs", "school.room": "!main" });
  const made: string[] = [];
  const create = async (name: string) => (made.push(name), `!new-${made.length}`);

  await ensureChannels(store, settings, "!main", create);
  assert.deepEqual(
    store.list().map((c) => [c.kind, c.room_id, c.name]),
    [
      ["main", "!main", "neo"],
      ["swejobs", "!jobs", "SWE jobs"],
      ["inbox", "!new-1", "Inbox"],
      ["school", "!new-2", "School"],
    ],
  );
  // School was posting into main, so it got a room of its own; the recipes now point at them.
  assert.deepEqual(made, ["Inbox", "School"]);
  assert.equal(settings.s["inbox.room"], "!new-1");
  assert.equal(settings.s["school.room"], "!new-2");

  await ensureChannels(store, settings, "!main", create);
  assert.equal(made.length, 2, "a second boot creates nothing");

  assert.equal(store.setMuted("!jobs", true), true);
  assert.equal(store.get("!jobs")?.muted, 1);
  assert.equal(store.setMuted("!elsewhere", true), false);
});

test("chat turns: recipe and daemon posts show, untagged; manager prompts don't", async () => {
  const { HistoryStore } = await import("../src/history/store.ts");
  const h = new HistoryStore(":memory:");
  h.add("!r", "t", "system", "[recipe:swejobs] 🚨 **Cloudflare** intern");
  h.add("!r", "t", "system", "[system] Task #3 finished. Relay this to Hanz.");
  h.add("!r", "t", "assistant", "Task 3 is done.");
  h.add("!r", "t", "system", "[daemon] neo restarted");
  h.add("!r", "t", "user", "nice");
  assert.deepEqual(
    h.chatTurns("!r").map((t) => [t.role, t.text]),
    [
      ["system", "🚨 **Cloudflare** intern"],
      ["assistant", "Task 3 is done."],
      ["system", "neo restarted"],
      ["user", "nice"],
    ],
  );
});
