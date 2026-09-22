import { test } from "node:test";
import assert from "node:assert/strict";
import { parseClaudeLine, parseCodexLine, buildInvocation } from "../src/harness.ts";
import { contextToPrompt, recentTurns } from "../src/transcript.ts";

test("claude stream-json: text, session id, result", () => {
  assert.deepEqual(parseClaudeLine('{"type":"system","subtype":"init","session_id":"s1"}'), { sessionId: "s1" });
  const a = parseClaudeLine(
    '{"type":"assistant","message":{"content":[{"type":"text","text":"hi"},{"type":"tool_use","name":"x"}]},"session_id":"s1"}',
  );
  assert.equal(a?.text, "hi");
  const d = parseClaudeLine('{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"yo"}}}');
  assert.equal(d?.text, "yo");
  const r = parseClaudeLine('{"type":"result","subtype":"error","is_error":true,"result":"boom","session_id":"s1"}');
  assert.equal(r?.done, true);
  assert.equal(r?.error, "boom");
  assert.equal(parseClaudeLine("   "), null);
  assert.equal(parseClaudeLine("plain text")?.text, "plain text\n");
});

test("codex --json: thread id, agent message, completion", () => {
  assert.equal(parseCodexLine('{"type":"thread.started","thread_id":"t1"}')?.sessionId, "t1");
  assert.equal(parseCodexLine('{"type":"item.completed","item":{"type":"agent_message","text":"done"}}')?.text, "done\n");
  assert.equal(parseCodexLine('{"type":"turn.completed"}')?.done, true);
  assert.equal(parseCodexLine('{"type":"turn.failed","error":{"message":"nope"}}')?.error, "nope");
});

const ctx = {
  messages: [
    { role: "user" as const, content: "first question", timestamp: 1 },
    {
      role: "assistant" as const,
      content: [{ type: "text" as const, text: "first answer" }],
      api: "x",
      provider: "p",
      model: "m",
      usage: {} as any,
      stopReason: "stop" as const,
      timestamp: 2,
    },
    { role: "user" as const, content: [{ type: "text" as const, text: "second question" }], timestamp: 3 },
  ],
};

test("invocation: fresh session sends transcript, resumed sends last user text", () => {
  const p = {
    id: "cc",
    kind: "subprocess" as const,
    command: ["claude", "-p", "--output-format", "stream-json"],
    resume: ["--resume"],
    criteria: "",
  };
  const fresh = buildInvocation(p, ctx as any, undefined);
  assert.deepEqual(fresh.args, ["-p", "--output-format", "stream-json"]);
  assert.match(fresh.prompt, /first question/);
  assert.match(fresh.prompt, /second question/);
  const resumed = buildInvocation(p, ctx as any, "s1");
  assert.deepEqual(resumed.args, ["-p", "--output-format", "stream-json", "--resume", "s1"]);
  assert.equal(resumed.prompt, "second question");
});

test("transcript helpers", () => {
  assert.equal(contextToPrompt({ messages: ctx.messages.slice(0, 1) } as any), "first question");
  const turns = recentTurns(ctx.messages as any);
  assert.deepEqual(
    turns.map((t) => t.role),
    ["user", "assistant", "user"],
  );
});
