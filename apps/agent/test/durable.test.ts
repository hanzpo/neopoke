import { test } from "node:test";
import assert from "node:assert/strict";
import { DatabaseSync } from "node:sqlite";
import {
  DurableTasks,
  hostLostHint,
  permanentHostError,
  hookSettings,
  parseTranscript,
  screenState,
  shPath,
  type DurableDeps,
} from "../src/tasks/durable.ts";
import { TaskStore, type Task } from "../src/tasks/store.ts";
import type { HostConfig, Tmux } from "../src/tasks/tmux.ts";

const READY = "❯ \n  ⏵⏵ bypass permissions on (shift+tab to cycle)";
const host: HostConfig = {
  prefix: [],
  tmux: "tmux",
  workRoot: "/home/ubuntu/projects",
  hookUrl: "http://127.0.0.1:7331",
  repo: "/opt/neopoke",
};

function fakeTmux(screens: string[] = [READY], windows = ["@5"]) {
  const calls: { args: string[]; input?: string }[] = [];
  const tmux: Tmux = {
    async run(args, input) {
      calls.push({ args, input });
      if (args[0] === "new-window") return "@5\n";
      if (args[0] === "capture-pane") return screens.length > 1 ? screens.shift()! : screens[0]!;
      if (args[0] === "list-windows") return windows.join("\n");
      // Panes numbered from 1, as with pane-base-index 1: found by position, not index.
      if (args[0] === "list-panes") return "2 %12\n1 %11\n";
      return "";
    },
  };
  return { tmux, calls };
}

function setup(answer: "finished" | "needs_hanz" | "continuing" = "finished", screens?: string[], extra: Partial<DurableDeps> = {}) {
  const store = new TaskStore(":memory:");
  const fake = fakeTmux(screens);
  const finished: Task[] = [];
  const blocked: [Task, string][] = [];
  const deps: DurableDeps = {
    store,
    hosts: { ec2: host, mac: { ...host, prefix: ["ssh", "mac"] } },
    jev: {
      configured: true,
      evaluate: (async () => ({
        answers: {
          state: {
            type: "choice",
            choice: answer,
            probabilities: {
              finished: answer === "finished" ? 0.9 : 0.05,
              needs_hanz: answer === "needs_hanz" ? 0.9 : 0.05,
              continuing: answer === "continuing" ? 0.9 : 0.05,
            },
            confidence: 0.9,
          },
        },
        usage: {},
        latencyMs: 1,
        model: "t",
      })) as any,
    },
    onFinished: (t) => void finished.push(t),
    onBlocked: (t, q) => void blocked.push([t, q]),
    tmux: () => fake.tmux,
    readFile: () => async () => "",
    pollMs: 1,
    readyTimeoutMs: 500,
    settleMs: 5,
    ...extra,
  };
  return { store, d: new DurableTasks(deps), calls: fake.calls, finished, blocked };
}

const wait = async (cond: () => boolean) => {
  for (let i = 0; i < 200 && !cond(); i++) await new Promise((r) => setTimeout(r, 5));
};

test("starts Claude in a window, answers the trust prompt, pastes the goal", async () => {
  const { store, d, calls } = setup("finished", [
    "loading",
    "Do you trust this folder?\n Yes, I trust this folder\nEnter to confirm",
    READY,
  ]);
  const t = store.create("!r", "fix the flaky test", "it's in packages/router", { kind: "durable" });
  assert.equal(store.nextQueued()?.id, undefined, "durable tasks are not in the worker queue");
  d.pump();
  await wait(() => store.get(t.id)!.progress === "Claude is working");
  const live = store.get(t.id)!;
  assert.equal(live.status, "running");
  assert.equal(live.tmux, "@5");
  assert.equal(live.cwd, "/home/ubuntu/projects");
  const claude = calls.find((c) => c.args.includes("-l") && c.args.at(-1)!.includes("claude --dangerously-skip-permissions"));
  assert.equal(claude!.args[2], "%11", "Claude goes in the first pane by position");
  assert.ok(claude!.args.at(-1)!.includes(`/durable/${t.id}/hook`), "hooks point at this task");
  assert.ok(
    calls.some((c) => c.args[0] === "send-keys" && c.args.at(-1) === "Down"),
    "trust prompt answered",
  );
  const pasted = calls.find((c) => c.args[0] === "load-buffer");
  assert.match(pasted!.input!, /fix the flaky test[\s\S]*packages\/router/);
});

test("hooks need the task's token; Stop goes through Jev to done or blocked", async () => {
  const done = setup("finished");
  const t = done.store.create("!r", "g", undefined, { kind: "durable" });
  done.d.pump();
  await wait(() => done.store.get(t.id)!.progress === "Claude is working");
  const token = done.store.get(t.id)!.hook_token!;
  assert.equal(await done.d.hook(t.id, "wrong", { hook_event_name: "Stop" }), false);
  assert.equal(await done.d.hook(t.id, token, { hook_event_name: "SessionStart", session_id: "s1", transcript_path: "/x.jsonl" }), true);
  assert.equal(done.store.get(t.id)!.claude_session, "s1");
  await done.d.hook(t.id, token, { hook_event_name: "Stop", last_assistant_message: "All tests pass." });
  await wait(() => done.store.get(t.id)!.status === "awaiting");
  assert.equal(done.store.get(t.id)!.status, "awaiting", "finishing a turn waits for Hanz, it is not done");
  assert.equal(done.finished.length, 1);
  // Hanz types a follow-up in the window: back to running.
  await done.d.hook(t.id, token, { hook_event_name: "UserPromptSubmit" });
  assert.equal(done.store.get(t.id)!.status, "running");

  const ask = setup("needs_hanz");
  const u = ask.store.create("!r", "g", undefined, { kind: "durable" });
  ask.d.pump();
  await wait(() => ask.store.get(u.id)!.progress === "Claude is working");
  await ask.d.hook(u.id, ask.store.get(u.id)!.hook_token!, {
    hook_event_name: "Stop",
    last_assistant_message: "Which branch should I use?",
  });
  await wait(() => ask.store.get(u.id)!.status === "blocked");
  assert.equal(ask.store.get(u.id)!.status, "blocked");
  assert.equal(ask.blocked[0]![1], "Which branch should I use?");
  assert.match(await ask.d.message(u.id, "use main"), /sent to Claude/);
  assert.equal(ask.store.get(u.id)!.status, "running");
});

test("an awaiting task left for a day is raised once, never closed", async () => {
  const { store, d } = setup();
  const stale: number[] = [];
  (d as any).d.onStale = (t: Task) => void stale.push(t.id);
  const t = store.create("!r", "g", undefined, { kind: "durable" });
  d.pump();
  await wait(() => store.get(t.id)!.progress === "Claude is working");
  await d.hook(t.id, store.get(t.id)!.hook_token!, { hook_event_name: "Stop", last_assistant_message: "Done." });
  await wait(() => store.get(t.id)!.status === "awaiting");
  const later = Date.now() + 25 * 3_600_000;
  await d.tick(later);
  await d.tick(later + 60_000);
  assert.deepEqual(stale, [t.id]);
  assert.equal(store.get(t.id)!.status, "awaiting");
  assert.notEqual(store.get(t.id)!.tmux, null);
});

test("background work: subagents, 'continuing' and an auto-resume never announce a stop", async () => {
  const { store, d, finished, blocked } = setup("finished");
  const t = store.create("!r", "research", undefined, { kind: "durable" });
  d.pump();
  await wait(() => store.get(t.id)!.progress === "Claude is working");
  const tok = store.get(t.id)!.hook_token!;
  await d.hook(t.id, tok, { hook_event_name: "SubagentStart", agent_id: "a1" });
  await d.hook(t.id, tok, { hook_event_name: "Stop", last_assistant_message: "Research agents are running." });
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(store.get(t.id)!.status, "running");
  assert.match(store.get(t.id)!.progress!, /1 background agent/);
  await d.hook(t.id, tok, { hook_event_name: "SubagentStop", agent_id: "a1" });
  // Claude stops, then resumes on its own before the stop settles: nothing is announced.
  await d.hook(t.id, tok, { hook_event_name: "Stop", last_assistant_message: "The research is done." });
  await d.hook(t.id, tok, { hook_event_name: "UserPromptSubmit" });
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(store.get(t.id)!.status, "running");
  assert.equal(finished.length + blocked.length, 0);
  // The real stop settles and is announced once.
  await d.hook(t.id, tok, { hook_event_name: "Stop", last_assistant_message: "Report written." });
  await wait(() => store.get(t.id)!.status === "awaiting");
  assert.equal(finished.length, 1);

  const c = setup("continuing");
  const u = c.store.create("!r", "build", undefined, { kind: "durable" });
  c.d.pump();
  await wait(() => c.store.get(u.id)!.progress === "Claude is working");
  await c.d.hook(u.id, c.store.get(u.id)!.hook_token!, {
    hook_event_name: "Stop",
    last_assistant_message: "The report is being written now.",
  });
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(c.store.get(u.id)!.status, "running");
  assert.equal(c.store.get(u.id)!.progress, "Continuing in the background");
});

test("Claude Code's helper agents and closed dialogs after a stop do not hide it", async () => {
  const { store, d, finished, blocked } = setup("finished");
  const t = store.create("!r", "g", undefined, { kind: "durable" });
  d.pump();
  await wait(() => store.get(t.id)!.progress === "Claude is working");
  const tok = store.get(t.id)!.hook_token!;
  await d.hook(t.id, tok, { hook_event_name: "Stop", last_assistant_message: "Done." });
  // Sent about 2s after a turn that used tools, with no SubagentStart before it.
  await d.hook(t.id, tok, { hook_event_name: "SubagentStop", agent_id: "helper" });
  await d.hook(t.id, tok, { hook_event_name: "Notification", notification_type: "elicitation_complete" });
  await wait(() => store.get(t.id)!.status === "awaiting");
  assert.equal(store.get(t.id)!.status, "awaiting");
  assert.equal(finished.length, 1);
  assert.equal(blocked.length, 0);
});

test("a stop whose settle timer was lost to a restart is announced by the watchdog", async () => {
  const { store, d, blocked } = setup("needs_hanz");
  const t = store.create("!r", "g", undefined, { kind: "durable" });
  store.setDurable(t.id, { tmux: "@5", transcript: "/t.jsonl", last_hook_at: new Date(Date.now() - 120_000).toISOString() });
  store.setStatus(t.id, "running", { progress: "Wrapping up" });
  (d as any).d.readFile = () => async () =>
    JSON.stringify({ type: "assistant", message: { model: "m", content: [{ type: "text", text: "Should I fix it?" }] } });
  await d.tick();
  await wait(() => store.get(t.id)!.status === "blocked");
  assert.equal(store.get(t.id)!.status, "blocked");
  assert.equal(blocked[0]![1], "Should I fix it?");
});

test("close kills the window; adopt fails tasks whose window is gone", async () => {
  const { store, d, calls } = setup();
  const t = store.create("!r", "g", undefined, { kind: "durable" });
  d.pump();
  await wait(() => store.get(t.id)!.progress === "Claude is working");
  await d.hook(t.id, store.get(t.id)!.hook_token!, { hook_event_name: "Stop", last_assistant_message: "Done." });
  await wait(() => store.get(t.id)!.status === "awaiting");
  assert.equal(store.get(t.id)!.status, "awaiting");
  await d.close(t.id);
  assert.ok(calls.some((c) => c.args[0] === "kill-window"));
  assert.equal(store.get(t.id)!.tmux, null);
  assert.equal(store.get(t.id)!.status, "done");

  const u = store.create("!r", "g2", undefined, { kind: "durable" });
  store.setDurable(u.id, { tmux: "@9" });
  store.setStatus(u.id, "running");
  await d.adopt(); // the fake only has @5
  assert.equal(store.get(u.id)!.status, "failed");
  assert.equal(store.failOrphans("restart"), 0, "durable tasks are not orphaned by a restart");
});

test("store adds the durable columns to an existing tasks table", () => {
  const path = `/tmp/neopoke-durable-${process.pid}.db`;
  const db = new DatabaseSync(path);
  db.exec(
    "create table tasks (id integer primary key autoincrement, room_id text not null, goal text not null, context text, status text not null default 'queued', created_at text, started_at text, finished_at text, result text, error text, progress text)",
  );
  db.exec("insert into tasks (room_id, goal) values ('!r', 'old')");
  db.close();
  const s = new TaskStore(path);
  assert.equal(s.get(1)!.kind, "ephemeral");
  assert.equal(s.create("!r", "new", undefined, { kind: "durable", host: "mac" }).host, "mac");
  s.close();
});

test("helpers: screen states, path quoting, hook settings", () => {
  assert.equal(screenState(READY), "ready");
  assert.equal(screenState("Yes, I trust this folder\nEnter to confirm"), "trust");
  assert.equal(screenState("Try it?\nEnter to confirm"), "dialog");
  assert.equal(shPath("~/projects/my repo"), "~/'projects/my repo'");
  const s = JSON.parse(hookSettings("http://h", 7, "tok"));
  assert.equal(s.disableAllHooks, false, "a user-level disableAllHooks must not silence task hooks");
  assert.match(s.hooks.Stop[0].hooks[0].command, /x-neopoke-hook:tok .*http:\/\/h\/durable\/7\/hook$/);
  assert.equal(hookSettings("http://h", 7, "tok").includes("'"), false, "safe inside single quotes");
  const withStatus = JSON.parse(hookSettings("http://h", 7, "tok", "/opt/neopoke"));
  assert.equal(withStatus.statusLine.command, "/opt/neopoke/apps/agent/scripts/claude-statusline.sh http://h 7 tok");
});

test("titles: Claude's ai-title, short prompts, cleaned model output", async () => {
  const { aiTitle, cleanTitle, promptAsTitle } = await import("../src/tasks/titles.ts");
  const jsonl = [
    JSON.stringify({ type: "user", message: { content: "x" } }),
    JSON.stringify({ type: "ai-title", aiTitle: "First guess" }),
    "not json",
    JSON.stringify({ type: "ai-title", aiTitle: "Market analysis for international students app" }),
  ].join("\n");
  assert.equal(aiTitle(jsonl), "Market analysis for international students app", "the newest title wins");
  assert.equal(aiTitle('{"type":"user"}'), null);
  assert.equal(promptAsTitle("find the due date for econ 371 a3."), "Find the due date for econ 371 a3");
  assert.equal(promptAsTitle("x".repeat(51)), null, "long prompts get a generated title");
  assert.equal(cleanTitle('\n  Title: "Fix the flaky swejobs test."\nmore'), "Fix the flaky swejobs test");
  assert.equal(cleanTitle("   "), null);

  const { store, d } = setup();
  const t = store.create("!r", "a long goal ".repeat(10), undefined, { kind: "durable" });
  (d as any).d.readFile = () => async () => jsonl;
  store.setDurable(t.id, { transcript: "/t.jsonl" });
  store.setTitle(t.id, "Generated title");
  await d.refreshTitle(t.id);
  assert.equal(store.get(t.id)!.title, "Market analysis for international students app", "Claude's title replaces a generated one");
  store.setTitle(t.id, "Late generated", true);
  assert.equal(store.get(t.id)!.title, "Market analysis for international students app", "a late generated title never clobbers it");
});

test("host loss: a Mac asleep stays quietly queued; a rejected key announces once", async () => {
  const { store, d } = setup();
  const lost: [Task, string][] = [];
  (d as any).d.onHostLost = (t: Task, note: string) => void lost.push([t, note]);
  const t = store.create("!r", "g", undefined, { kind: "durable", host: "mac" });

  // The Mac is asleep: time out, wait, and never announce.
  (d as any).d.tmux = () =>
    ({
      run: async () => {
        throw new Error("tmux has-session on mac: Operation timed out");
      },
    }) as Tmux;
  d.pump();
  await wait(() => store.get(t.id)!.progress?.startsWith("waiting for mac:") ?? false);
  assert.equal(store.get(t.id)!.status, "queued", "an offline host keeps the task queued");
  assert.equal(lost.length, 0, "no announcement while the host is merely unreachable");
  d.pump();
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(lost.length, 0);

  // The key is rejected: announce once per distinct cause, keep retrying quietly.
  (d as any).d.tmux = () =>
    ({
      run: async () => {
        throw new Error("tmux has-session on mac: hanzp@hanzs-macbook-pro: Permission denied (publickey,password,keyboard-interactive).");
      },
    }) as Tmux;
  d.pump();
  await wait(() => lost.length === 1);
  assert.match(lost[0]![1]!, /^waiting for mac: .*Permission denied/);
  assert.equal(store.get(t.id)!.status, "queued", "still queued, so it starts on its own once fixed");
  d.pump();
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(lost.length, 1, "no repeat while the cause does not change");
});

test("permanentHostError and its Hanz-facing hint", () => {
  for (const permanent of [
    "tmux has-session on mac: hanzp@hanzs-macbook-pro: Permission denied (publickey,password,keyboard-interactive).",
    "tmux new-session on mac: /opt/homebrew/bin/tmux: command not found",
    "ssh: /Users/hanzp/.ssh/known_hosts: No such file or directory",
    "ssh: REMOTE HOST IDENTIFICATION HAS CHANGED!",
  ]) {
    assert.ok(permanentHostError({ message: permanent }), permanent);
  }
  assert.equal(hostLostHint({ message: "x: Permission denied (publickey)" }), "the host rejected the server's SSH key");
  assert.equal(hostLostHint({ message: "tmux: command not found" }), "neopoke's remote command is missing there");
  for (const transient of [
    "Operation timed out",
    "Connection refused",
    "Could not resolve hostname",
    "kex_exchange_identification: read: reset",
    "No route to host",
  ]) {
    assert.ok(!permanentHostError({ message: transient }), transient);
    assert.equal(hostLostHint({ message: transient }), "");
  }
});

test("pictures: EC2 Claude opens the daemon's copy; the Mac gets its own over SSH", async () => {
  const id = "0b7e5c9e-1111-4222-8333-444455556666.png";
  const local = `/home/neo/.neopoke/workspace/chat-media/${id}`;
  const uploads: string[] = [];
  const { store, d, calls } = setup("finished", undefined, {
    picture: (pid) => (pid === id ? { data: Buffer.from("png"), path: local } : undefined),
    upload: async (h, name) => (uploads.push(`${h}:${name}`), `/Users/hanz/.cache/neopoke/pictures/${name}`),
  });
  const pasted = () => calls.filter((c) => c.args[0] === "load-buffer").at(-1)!.input!;
  const ec2 = store.create("!r", "g", undefined, { kind: "durable", host: "ec2" });
  store.setDurable(ec2.id, { tmux: "@5" });
  store.setStatus(ec2.id, "running");
  await d.message(ec2.id, "what's wrong here?", [{ path: local }]);
  assert.equal(pasted(), `what's wrong here?\n[Picture: ${local}]`);
  assert.deepEqual(uploads, []);

  const mac = store.create("!r", "g", undefined, { kind: "durable", host: "mac" });
  store.setDurable(mac.id, { tmux: "@5" });
  store.setStatus(mac.id, "running");
  await d.message(mac.id, "", [{ path: local }]);
  assert.equal(pasted(), `[Picture: /Users/hanz/.cache/neopoke/pictures/${id}]`, "a picture needs no words");
  // neo forwarding a picture it was sent: the path in its own text is copied too.
  await d.message(mac.id, `see [Picture: ${local}]`);
  assert.match(pasted(), /^see \[Picture: \/Users\/hanz/);
  assert.deepEqual(uploads, [`mac:${id}`, `mac:${id}`]);
});

test("transcript: picture markers become images on the message", () => {
  const id = "0b7e5c9e-1111-4222-8333-444455556666.jpg";
  const line = { type: "user", timestamp: "t", message: { role: "user", content: `fix this layout\n[Picture: /x/chat-media/${id}]` } };
  const [e] = parseTranscript(JSON.stringify(line));
  assert.equal(e!.text, "fix this layout");
  assert.deepEqual(e!.images, [id]);
  const only = parseTranscript(JSON.stringify({ ...line, message: { role: "user", content: `[Picture: ~/.cache/neopoke/pictures/${id}]` } }));
  assert.deepEqual([only[0]!.text, only[0]!.images], ["", [id]]);
});
