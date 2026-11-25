// neopoke's OpenCode plugin, loaded only into durable tasks (OPENCODE_CONFIG_DIR points
// here; the NEOPOKE_* variables name the task). It posts the hooks Claude Code would
// (internal/tasks/agent.go) and writes the conversation as the board's transcript entries.
import { appendFileSync, mkdirSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

const { NEOPOKE_HOOK_URL: url, NEOPOKE_HOOK_TOKEN: token, NEOPOKE_TASK: task } = process.env;

const THINKING_MAX = 2_000;
const TOOL_INPUT_MAX = 600;
const RESULT_MAX = 1_500;
const LAST_MESSAGE_MAX = 16_384;

function clip(value, max) {
  const s = String(value ?? "");
  return s.length > max ? s.slice(0, max) + "…" : s;
}

export default {
  id: "neopoke",
  async setup(ctx) {
    if (!url || !token || !task) return;
    const dir = join(homedir(), ".cache", "neopoke", "opencode");
    mkdirSync(dir, { recursive: true });
    const transcript = join(dir, `task-${task}.jsonl`);

    const write = (entry) => {
      try {
        appendFileSync(transcript, JSON.stringify({ ts: new Date().toISOString(), ...entry }) + "\n");
      } catch (err) {
        console.error(`[neopoke-plugin] transcript write failed: ${err?.message ?? err}`);
      }
    };

    let postQueue = Promise.resolve();
    const post = (body) => {
      postQueue = postQueue
        .then(async () => {
          const res = await fetch(url, {
            method: "POST",
            headers: { "content-type": "application/json", "x-neopoke-hook": token },
            body: JSON.stringify(body),
            signal: AbortSignal.timeout(10_000),
          });
          if (!res.ok) {
            console.error(`[neopoke-plugin] hook ${body.hook_event_name} returned HTTP ${res.status}`);
          }
        })
        .catch((err) => {
          console.error(`[neopoke-plugin] hook ${body.hook_event_name} failed: ${err?.message ?? err}`);
        });
      return postQueue;
    };

    // The first non-parented session seen (created or resumed via --session) is the task's;
    // any other session is treated as a subagent.
    const state = {
      rootSessionId: null,
      model: "",
      lastAssistantMessage: "",
      pendingTools: new Map(),
    };

    const ensureRoot = (session, parentID) => {
      if (state.rootSessionId === null && session && !parentID) {
        state.rootSessionId = session;
        post({ hook_event_name: "SessionStart", session_id: session, transcript_path: transcript });
        return true;
      }
      return false;
    };

    const controller = new AbortController();
    void (async () => {
      for await (const event of ctx.event.subscribe({ signal: controller.signal })) {
        const d = event.data ?? {};
        const session = d.sessionID;

        if (event.type === "permission.asked" || event.type === "session.question.asked") {
          ensureRoot(session, d.parentID);
          if (state.rootSessionId && (!session || session === state.rootSessionId)) {
            post({
              hook_event_name: "Notification",
              session_id: state.rootSessionId,
              notification_type: "agent_needs_input",
              message: d.title ?? d.question ?? "OpenCode is waiting for input",
            });
          }
          continue;
        }
        if (!session) continue;

        if (event.type === "session.created") {
          if (!ensureRoot(session, d.parentID) && session !== state.rootSessionId) {
            post({ hook_event_name: "SubagentStart", session_id: state.rootSessionId, agent_id: session });
          }
          continue;
        }

        // Resumed sessions (--session) may not emit session.created; adopt the first non-parented session event.
        ensureRoot(session, d.parentID);

        if (session !== state.rootSessionId) {
          if (/^session\.execution\.(succeeded|failed|cancelled|aborted)$/.test(event.type)) {
            post({ hook_event_name: "SubagentStop", session_id: state.rootSessionId, agent_id: session });
          }
          continue;
        }

        switch (event.type) {
          case "session.inbox.enqueued":
            if (d.item?.type === "user" && d.item.payload?.text) {
              write({ role: "user", kind: "text", text: d.item.payload.text });
            }
            break;
          case "session.execution.started":
            state.lastAssistantMessage = "";
            post({ hook_event_name: "UserPromptSubmit", session_id: session });
            break;
          case "session.step.started":
            if (d.model?.id) {
              state.model = d.model.providerID ? `${d.model.providerID}/${d.model.id}` : d.model.id;
            }
            break;
          case "session.reasoning.ended":
            if (d.text?.trim()) {
              write({ role: "assistant", kind: "thinking", text: clip(d.text, THINKING_MAX), model: state.model });
            }
            break;
          case "session.text.ended":
            if (d.text?.trim()) {
              state.lastAssistantMessage = d.text;
              write({ role: "assistant", kind: "text", text: d.text, model: state.model });
            }
            break;
          case "session.tool.input.started":
            state.pendingTools.set(d.id, d.name);
            break;
          case "session.tool.called":
            write({
              role: "assistant",
              kind: "tool",
              text: `${state.pendingTools.get(d.id) ?? "tool"} ${clip(JSON.stringify(d.input ?? {}), TOOL_INPUT_MAX)}`,
              model: state.model,
            });
            break;
          case "session.tool.success":
          case "session.tool.failed":
          case "session.tool.error": {
            state.pendingTools.delete(d.id);
            const raw = Array.isArray(d.content) ? d.content.map((c) => c.text ?? "").join("") : String(d.error?.message ?? d.error ?? "");
            write({ role: "user", kind: "result", text: clip(raw, RESULT_MAX) });
            break;
          }
          case "session.renamed":
            if (d.title) write({ kind: "title", text: d.title });
            break;
          case "session.compacted":
            write({ role: "user", kind: "compact", text: d.summary ?? "" });
            break;
          default:
            if (/^session\.execution\.(succeeded|failed|cancelled|aborted)$/.test(event.type)) {
              const failed = event.type !== "session.execution.succeeded";
              const errMessage = d.error?.message ?? (typeof d.error === "string" ? d.error : "");
              let lastMessage;
              if (failed && errMessage) {
                const prefix = state.lastAssistantMessage
                  ? `${clip(state.lastAssistantMessage, Math.max(0, LAST_MESSAGE_MAX - errMessage.length - 12))}\n\nError: `
                  : "";
                lastMessage = clip(`${prefix}${errMessage}`, LAST_MESSAGE_MAX);
              } else {
                lastMessage = clip(state.lastAssistantMessage || errMessage || "", LAST_MESSAGE_MAX);
              }
              const payload = {
                hook_event_name: "Stop",
                session_id: session,
                last_assistant_message: lastMessage,
              };
              if (failed && errMessage) payload.error = clip(errMessage, 2_000);
              post(payload);
            }
        }
      }
    })().catch((err) => {
      if (err?.name !== "AbortError") {
        console.error(`[neopoke-plugin] event stream error: ${err?.message ?? err}`);
      }
    });
    return () => controller.abort();
  },
};
