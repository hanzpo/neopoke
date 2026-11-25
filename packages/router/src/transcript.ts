import type { Message } from "@earendil-works/pi-ai";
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

/** Strip injected context blocks from a prompt and cap length for Jev routing. */
export function cleanPrompt(prompt: string, maxChars = 1500): string {
  const stripped = prompt
    .replace(/\[earlier conversation\][\s\S]*?\[\/earlier conversation\]/gi, "")
    .replace(/\[memory\][\s\S]*?\[\/memory\]/gi, "")
    .replace(/\n{3,}/g, "\n\n")
    .trim();
  if (stripped.length <= maxChars) return stripped;
  return maxChars > 1 ? stripped.slice(0, maxChars - 1) + "…" : stripped.slice(0, maxChars);
}

/** Compact recent turns for Jev state, prioritizing user/assistant turns over tool results. */
export function recentTurns(messages: Message[], n = 6, maxChars = 400): TranscriptTurn[] {
  if (n <= 0) return [];
  const entries: { idx: number; role: TranscriptTurn["role"]; text: string }[] = [];
  for (let idx = 0; idx < messages.length; idx++) {
    const m = messages[idx]!;
    const role: TranscriptTurn["role"] = m.role === "toolResult" ? "tool" : m.role === "assistant" ? "assistant" : "user";
    const text = messageText(m).trim();
    if (!text) continue;
    entries.push({ idx, role, text: text.length > maxChars ? text.slice(0, maxChars) + "…" : text });
  }
  const convo = entries.filter((e) => e.role !== "tool").slice(-n);
  if (convo.length >= n) return convo.map(({ role, text }) => ({ role, text }));
  const tools = entries.filter((e) => e.role === "tool").slice(-(n - convo.length));
  return [...convo, ...tools].sort((a, b) => a.idx - b.idx).map(({ role, text }) => ({ role, text }));
}
