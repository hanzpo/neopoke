// Subprocess "harness" provider: runs CLI agents (claude -p, codex exec) as a pi model.
// The harness owns its own context, so we send only the newest user turn once a
// harness session exists, and a transcript summary the first time.
import { spawn } from "node:child_process";
import { createInterface } from "node:readline";
import {
  type AssistantMessage,
  type AssistantMessageEventStream,
  type Context,
  type Model,
  type SimpleStreamOptions,
  createAssistantMessageEventStream,
} from "@earendil-works/pi-ai";
import type { SubprocessProvider } from "./registry.ts";
import { contextToPrompt, lastUserText } from "./transcript.ts";

export const HARNESS_PROVIDER_ID = "neopoke-harness";

/** Parsed line from a harness's JSONL output. */
export interface HarnessEvent {
  text?: string; // text to append to the assistant message
  sessionId?: string; // harness-side session id to resume later
  done?: boolean;
  error?: string;
}

/** Tolerant parsers. Unknown lines are ignored; non-JSON lines are treated as text. */
export function parseClaudeLine(line: string): HarnessEvent | null {
  const j = safeJson(line);
  if (!j) return line.trim() ? { text: line + "\n" } : null;
  const ev: HarnessEvent = {};
  if (typeof j.session_id === "string") ev.sessionId = j.session_id;
  if (j.type === "assistant" && Array.isArray(j.message?.content)) {
    ev.text = j.message.content
      .filter((c: any) => c?.type === "text")
      .map((c: any) => c.text)
      .join("");
  } else if (j.type === "stream_event" && j.event?.type === "content_block_delta" && j.event.delta?.type === "text_delta") {
    ev.text = j.event.delta.text;
  } else if (j.type === "result") {
    ev.done = true;
    if (j.is_error) ev.error = typeof j.result === "string" ? j.result : "harness reported an error";
  }
  return ev;
}

export function parseCodexLine(line: string): HarnessEvent | null {
  const j = safeJson(line);
  if (!j) return line.trim() ? { text: line + "\n" } : null;
  const ev: HarnessEvent = {};
  if (j.type === "thread.started" && typeof j.thread_id === "string") ev.sessionId = j.thread_id;
  if (j.type === "item.completed" && j.item?.type === "agent_message" && typeof j.item.text === "string") ev.text = j.item.text + "\n";
  if (j.type === "turn.completed") ev.done = true;
  if (j.type === "turn.failed" || j.type === "error") {
    ev.done = true;
    ev.error = j.error?.message ?? j.message ?? "harness failed";
  }
  return ev;
}

export function parserFor(command: string[]): (line: string) => HarnessEvent | null {
  const bin = command[0] ?? "";
  if (/codex/.test(bin)) return parseCodexLine;
  return parseClaudeLine;
}

export interface HarnessSessionStore {
  get(providerId: string): string | undefined;
  set(providerId: string, sessionId: string): void;
  clear(providerId: string): void;
}

/**
 * Build the args for one harness turn. Exported for tests.
 * With a stored session we resume and send only the newest user text;
 * without one we send the whole transcript rendered as a prompt.
 */
export function buildInvocation(
  p: SubprocessProvider,
  context: Context,
  sessionId: string | undefined,
): { args: string[]; prompt: string } {
  const [, ...rest] = p.command;
  const args = [...rest];
  let prompt: string;
  if (sessionId && p.resume && p.resume.length > 0) {
    args.push(...p.resume, sessionId);
    prompt = lastUserText(context) ?? "";
  } else {
    prompt = contextToPrompt(context);
  }
  return { args, prompt };
}

export function makeHarnessStream(p: SubprocessProvider, sessions: HarnessSessionStore, cwd: string) {
  return function streamHarness(model: Model<any>, context: Context, options?: SimpleStreamOptions): AssistantMessageEventStream {
    const stream = createAssistantMessageEventStream();
    const output: AssistantMessage = {
      role: "assistant",
      content: [],
      api: model.api,
      provider: model.provider,
      model: model.id,
      usage: {
        input: 0,
        output: 0,
        cacheRead: 0,
        cacheWrite: 0,
        totalTokens: 0,
        cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 },
      },
      stopReason: "pending",
      timestamp: Date.now(),
    };

    (async () => {
      const bin = p.command[0]!;
      const { args, prompt } = buildInvocation(p, context, sessions.get(p.id));
      const parse = parserFor(p.command);
      try {
        await (options as any)?.onPayload?.({ command: bin, args, prompt }, model);
        stream.push({ type: "start", partial: output });
        output.content.push({ type: "text", text: "" });
        const idx = 0;
        stream.push({ type: "text_start", contentIndex: idx, partial: output });

        const child = spawn(bin, [...args, prompt], { cwd, stdio: ["ignore", "pipe", "pipe"], env: process.env });
        const onAbort = () => child.kill("SIGTERM");
        options?.signal?.addEventListener("abort", onAbort, { once: true });

        let stderr = "";
        child.stderr.on("data", (d) => (stderr += d.toString()));

        let harnessError: string | undefined;
        const rl = createInterface({ input: child.stdout });
        for await (const line of rl) {
          const ev = parse(line);
          if (!ev) continue;
          if (ev.sessionId) sessions.set(p.id, ev.sessionId);
          if (ev.text) {
            const block = output.content[idx];
            if (block && block.type === "text") {
              block.text += ev.text;
              stream.push({ type: "text_delta", contentIndex: idx, delta: ev.text, partial: output });
            }
          }
          if (ev.error) harnessError = ev.error;
        }
        const code: number | null = await new Promise((resolve) => child.on("close", resolve));
        options?.signal?.removeEventListener("abort", onAbort);

        const block = output.content[idx];
        stream.push({ type: "text_end", contentIndex: idx, content: block?.type === "text" ? block.text : "", partial: output });

        if (options?.signal?.aborted) {
          output.stopReason = "aborted";
          throw new Error("aborted");
        }
        if (harnessError || (code !== 0 && code !== null)) {
          throw new Error(harnessError ?? `${bin} exited with ${code}${stderr ? `: ${stderr.trim().slice(0, 500)}` : ""}`);
        }
        output.stopReason = "stop";
        stream.push({ type: "done", reason: "stop", message: output });
        stream.end();
      } catch (err) {
        if (output.stopReason !== "aborted") output.stopReason = "error";
        output.errorMessage = err instanceof Error ? err.message : String(err);
        stream.push({ type: "error", reason: output.stopReason, error: output });
        stream.end();
      }
    })();

    return stream;
  };
}

function safeJson(line: string): any | null {
  const t = line.trim();
  if (!t.startsWith("{")) return null;
  try {
    return JSON.parse(t);
  } catch {
    return null;
  }
}
