// Turn a message (plus a little context) into self-contained fact sentences.
// Only called when Jev's gate says the message contains something durable,
// so this LLM call is rare. Uses a toolless, extension-free pi run pinned to
// the cheap `extract` model from models.yaml (Jev cannot generate text; this is
// the one generation step).
import { spawn } from "node:child_process";
import type { FactKind } from "./store.ts";
import type { Turn } from "./policy.ts";
import { modelFor } from "../../../../packages/router/src/models.ts";

export interface Extracted {
  text: string;
  kind: FactKind;
}

const SYSTEM = `You extract durable facts about Hanz from one chat message.
Output ONLY a JSON array of objects: {"text": string, "kind": "preference"|"fact"|"goal"|"ephemeral"}.
Rules:
- Each "text" is one self-contained third-person sentence about Hanz, understandable with no context, e.g. "Hanz prefers spaces over tabs."
- Only include things that would still be true and useful weeks from now, or mark them "ephemeral" if they expire within weeks.
- Do not include questions, requests, opinions about the assistant, or restatements of the recent turns unless the message confirms them.
- If nothing qualifies, output [].`;

export function extractFacts(prompt: string, recent: Turn[], opts: { model?: string; timeoutMs?: number } = {}): Promise<Extracted[]> {
  const model = opts.model ?? process.env.NEOPOKE_EXTRACT_MODEL ?? modelFor("extract");
  const context = recent.length
    ? `Recent turns for context (do not extract from these):\n${recent.map((t) => `${t.role}: ${t.text}`).join("\n")}\n\n`
    : "";
  const user = `${context}Message from Hanz:\n"""\n${prompt}\n"""`;
  return new Promise((resolve) => {
    const child = spawn("pi", ["-p", "--no-tools", "--no-extensions", "--no-session", "--model", model, "--system-prompt", SYSTEM, user], {
      stdio: ["ignore", "pipe", "pipe"],
      env: process.env,
    });
    let out = "";
    child.stdout.on("data", (d) => (out += d.toString()));
    const timer = setTimeout(() => child.kill("SIGTERM"), opts.timeoutMs ?? 60_000);
    child.on("close", () => {
      clearTimeout(timer);
      resolve(parseFacts(out));
    });
    child.on("error", () => {
      clearTimeout(timer);
      resolve([]);
    });
  });
}

const KINDS = new Set<FactKind>(["preference", "fact", "goal", "ephemeral"]);

/** Tolerant parse: finds the first JSON array in the output. */
export function parseFacts(raw: string): Extracted[] {
  const start = raw.indexOf("[");
  const end = raw.lastIndexOf("]");
  if (start < 0 || end <= start) return [];
  try {
    const arr = JSON.parse(raw.slice(start, end + 1));
    if (!Array.isArray(arr)) return [];
    return arr
      .filter((x) => x && typeof x.text === "string" && x.text.trim().length > 3)
      .map((x) => ({ text: String(x.text).trim(), kind: KINDS.has(x.kind) ? (x.kind as FactKind) : "fact" }));
  } catch {
    return [];
  }
}
