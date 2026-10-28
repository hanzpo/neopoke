// neopoke's OpenCode plugin, loaded only into durable tasks (OPENCODE_CONFIG_DIR points
// here; the NEOPOKE_* variables name the task). It posts the hooks Claude Code would
// (internal/tasks/agent.go) and writes the conversation as the board's transcript entries.
import { appendFileSync, mkdirSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

const { NEOPOKE_HOOK_URL: url, NEOPOKE_HOOK_TOKEN: token, NEOPOKE_TASK: task } = process.env;

export default {
  id: "neopoke",
  async setup(ctx) {
    if (!url || !token || !task) return;
    const dir = join(homedir(), ".cache", "neopoke", "opencode");
    mkdirSync(dir, { recursive: true });
    const transcript = join(dir, `task-${task}.jsonl`);
    const write = (entry) => appendFileSync(transcript, JSON.stringify({ ts: new Date().toISOString(), ...entry }) + "\n");
    const post = (body) =>
      fetch(url, {
        method: "POST",
        headers: { "content-type": "application/json", "x-neopoke-hook": token },
        body: JSON.stringify(body),
        signal: AbortSignal.timeout(10_000),
      }).catch(() => {});

    // The first session is the task's; any other is a subagent of it.
    let root = null;
    let model = "";
    let last = "";
    const tools = new Map();

    const controller = new AbortController();
    void (async () => {
      for await (const event of ctx.event.subscribe({ signal: controller.signal })) {
        const d = event.data ?? {};
        const session = d.sessionID;
        if (event.type === "permission.asked" || event.type === "session.question.asked") {
          if (root && (!session || session === root))
            post({ hook_event_name: "Notification", session_id: root, notification_type: "agent_needs_input", message: d.title ?? d.question ?? "OpenCode is waiting for input" });
          continue;
        }
        if (!session) continue;
        if (event.type === "session.created") {
          if (root === null && !d.parentID) {
            root = session;
            post({ hook_event_name: "SessionStart", session_id: session, transcript_path: transcript });
          } else if (session !== root) {
            post({ hook_event_name: "SubagentStart", session_id: root, agent_id: session });
          }
          continue;
        }
        if (session !== root) {
          if (/^session\.execution\.(succeeded|failed|cancelled|aborted)$/.test(event.type))
            post({ hook_event_name: "SubagentStop", session_id: root, agent_id: session });
          continue;
        }
        switch (event.type) {
          case "session.inbox.enqueued":
            if (d.item?.type === "user" && d.item.payload?.text) write({ role: "user", kind: "text", text: d.item.payload.text });
            break;
          case "session.execution.started":
            last = "";
            post({ hook_event_name: "UserPromptSubmit", session_id: session });
            break;
          case "session.step.started":
            if (d.model?.id) model = d.model.providerID ? `${d.model.providerID}/${d.model.id}` : d.model.id;
            break;
          case "session.reasoning.ended":
            if (d.text?.trim()) write({ role: "assistant", kind: "thinking", text: d.text, model });
            break;
          case "session.text.ended":
            if (d.text?.trim()) {
              last = d.text;
              write({ role: "assistant", kind: "text", text: d.text, model });
            }
            break;
          case "session.tool.input.started":
            tools.set(d.id, d.name);
            break;
          case "session.tool.called":
            write({ role: "assistant", kind: "tool", text: `${tools.get(d.id) ?? "tool"} ${JSON.stringify(d.input ?? {})}`, model });
            break;
          case "session.tool.success":
          case "session.tool.failed":
          case "session.tool.error": {
            const text = Array.isArray(d.content) ? d.content.map((c) => c.text ?? "").join("") : String(d.error?.message ?? d.error ?? "");
            write({ role: "user", kind: "result", text });
            break;
          }
          case "session.renamed":
            if (d.title) write({ kind: "title", text: d.title });
            break;
          case "session.compacted":
            write({ role: "user", kind: "compact", text: d.summary ?? "" });
            break;
          default:
            if (/^session\.execution\.(succeeded|failed|cancelled|aborted)$/.test(event.type))
              post({ hook_event_name: "Stop", session_id: session, last_assistant_message: last || d.error?.message || "" });
        }
      }
    })().catch(() => {});
    return () => controller.abort();
  },
};
