import type { Context, Message } from "@earendil-works/pi-ai";
import type { TranscriptTurn } from "./decide.ts";

export function messageText(m: Message): string {
  if (m.role === "user") {
    return typeof m.content === "string"
      ? m.content
      : m.content
          .filter((c) => c.type === "text")
          .map((c: any) => c.text)
          .join("\n");
  }
  if (m.role === "assistant") {
    return m.content
      .map((c) => (c.type === "text" ? c.text : c.type === "toolCall" ? `[tool ${c.name}]` : ""))
      .filter(Boolean)
      .join("\n");
  }
  if (m.role === "toolResult") {
    return m.content
      .filter((c) => c.type === "text")
      .map((c: any) => c.text)
      .join("\n");
  }
  return "";
}

/** Compact recent turns for Jev state. */
export function recentTurns(messages: Message[], n = 6, maxChars = 400): TranscriptTurn[] {
  const out: TranscriptTurn[] = [];
  for (const m of messages.slice(-n)) {
    const role = m.role === "toolResult" ? "tool" : m.role;
    const text = messageText(m).trim();
    if (!text) continue;
    out.push({ role, text: text.length > maxChars ? text.slice(0, maxChars) + "…" : text });
  }
  return out;
}

export function lastUserText(context: Context): string | undefined {
  for (let i = context.messages.length - 1; i >= 0; i--) {
    const m = context.messages[i]!;
    if (m.role === "user") return messageText(m);
  }
  return undefined;
}

/** Render the whole pi context as one prompt for a harness that has no session yet. */
export function contextToPrompt(context: Context): string {
  const msgs = context.messages;
  const last = lastUserText(context) ?? "";
  const prior = msgs
    .slice(0, -1)
    .map((m) => `${m.role === "toolResult" ? "tool" : m.role}: ${messageText(m)}`)
    .filter((s) => s.length > 6);
  if (prior.length === 0) return last;
  const history = prior.join("\n\n").slice(-12_000);
  return `Context from the conversation so far (may be truncated):\n\n${history}\n\n---\n\nNow handle this request:\n\n${last}`;
}
