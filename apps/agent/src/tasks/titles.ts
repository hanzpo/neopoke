// Short titles for task cards. Claude tasks use the title Claude Code writes into its
// own transcript (an "ai-title" line); everything else, and Claude tasks before that
// exists, gets one from the cheap `title` model. Prompts that are already short are
// used as they are.
import { spawn } from "node:child_process";

const SYSTEM = `You write a title for a task someone asked an assistant to do.
Output only the title: 3 to 8 words, sentence case, no quotes, no trailing period.
Name the thing being done, not who asked. Example: "Market analysis for an international student app".`;

/** First line, no quotes or trailing period, at most 80 characters; null if nothing usable. */
export function cleanTitle(raw: string): string | null {
  const line = raw
    .split("\n")
    .map((l) => l.trim())
    .find(Boolean);
  if (!line) return null;
  const t = line
    .replace(/^(title:\s*)/i, "")
    .replace(/^["'“”`*]+|["'“”`*.]+$/g, "")
    .trim();
  return t ? t.slice(0, 80) : null;
}

/** A short prompt is its own title: just capitalise it. */
export function promptAsTitle(goal: string): string | null {
  const g = goal.trim().replace(/\s+/g, " ");
  return g.length > 0 && g.length <= 50 ? g[0]!.toUpperCase() + g.slice(1).replace(/[.]$/, "") : null;
}

/** The newest title Claude Code wrote into a session transcript, if any. */
export function aiTitle(jsonl: string): string | null {
  let title: string | null = null;
  for (const line of jsonl.split("\n")) {
    if (!line.includes('"ai-title"')) continue;
    try {
      const e = JSON.parse(line);
      if (e.type === "ai-title" && typeof e.aiTitle === "string" && e.aiTitle.trim()) title = e.aiTitle.trim();
    } catch {}
  }
  return title;
}

/** Ask the cheap model for a title. Resolves null on any failure; titles are cosmetic. */
export function generateTitle(goal: string, model: string, timeoutMs = 30_000): Promise<string | null> {
  return new Promise((resolve) => {
    const child = spawn(
      "pi",
      ["-p", "--no-tools", "--no-extensions", "--no-session", "--model", model, "--system-prompt", SYSTEM, goal.slice(0, 4000)],
      {
        stdio: ["ignore", "pipe", "ignore"],
        env: process.env,
      },
    );
    let out = "";
    child.stdout.on("data", (d) => (out += d.toString()));
    const timer = setTimeout(() => child.kill("SIGTERM"), timeoutMs);
    child.on("close", () => {
      clearTimeout(timer);
      resolve(cleanTitle(out));
    });
    child.on("error", () => {
      clearTimeout(timer);
      resolve(null);
    });
  });
}
