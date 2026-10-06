// Usage for the board's home page. Claude's limits come from the status line of
// durable sessions (only Claude Code sees them); OpenCode Go reports its own.
import { readFileSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

export interface Window {
  used_percentage: number;
  resets_at: number;
}
export interface ClaudeUsage {
  five_hour?: Window;
  seven_day?: Window;
  at: string;
}
export interface GoWindow {
  percent: number;
  resetsAt: string;
}
export interface GoUsage {
  rolling?: GoWindow;
  weekly?: GoWindow;
  monthly?: GoWindow;
  at: string;
}

const GO_USAGE_URL = "https://opencode.ai/zen/go/v1/usage";

/** The OpenCode Go key: env first, else pi's auth.json (where neo's key lives). */
export function goKey(env: NodeJS.ProcessEnv = process.env): string | undefined {
  if (env.OPENCODE_API_KEY) return env.OPENCODE_API_KEY;
  const dir = env.PI_CODING_AGENT_DIR ?? join(homedir(), ".pi", "agent");
  try {
    return JSON.parse(readFileSync(join(dir, "auth.json"), "utf8"))["opencode-go"]?.key;
  } catch {
    return undefined;
  }
}

/** Keep only a well-formed rate_limits window from Claude's status-line JSON. */
function window(w: unknown): Window | undefined {
  const o = w as { used_percentage?: unknown; resets_at?: unknown } | undefined;
  return o && typeof o.used_percentage === "number" && typeof o.resets_at === "number"
    ? { used_percentage: o.used_percentage, resets_at: o.resets_at }
    : undefined;
}

export class UsageService {
  private file: string;
  private claude: ClaudeUsage | null = null;
  private go: { value: GoUsage | null; fetched: number } = { value: null, fetched: 0 };
  private fetchImpl: typeof fetch;

  constructor(home: string, fetchImpl: typeof fetch = fetch) {
    this.file = join(home, "claude-usage.json");
    this.fetchImpl = fetchImpl;
    try {
      this.claude = JSON.parse(readFileSync(this.file, "utf8"));
    } catch {}
  }

  /** A status-line report from a durable session (the whole status-line JSON). */
  reportClaude(statusLine: { rate_limits?: { five_hour?: unknown; seven_day?: unknown } }) {
    const five_hour = window(statusLine.rate_limits?.five_hour);
    const seven_day = window(statusLine.rate_limits?.seven_day);
    if (!five_hour && !seven_day) return;
    this.claude = { five_hour, seven_day, at: new Date().toISOString() };
    try {
      writeFileSync(this.file, JSON.stringify(this.claude));
    } catch {}
  }

  private async fetchGo(): Promise<GoUsage | null> {
    if (Date.now() - this.go.fetched < 60_000) return this.go.value;
    this.go.fetched = Date.now();
    const key = goKey();
    if (!key) return (this.go.value = null);
    try {
      const res = await this.fetchImpl(GO_USAGE_URL, { headers: { authorization: `Bearer ${key}` }, signal: AbortSignal.timeout(8000) });
      if (!res.ok) return this.go.value;
      const u = ((await res.json()) as { usage?: Omit<GoUsage, "at"> }).usage;
      this.go.value = u ? { rolling: u.rolling, weekly: u.weekly, monthly: u.monthly, at: new Date().toISOString() } : null;
    } catch {}
    return this.go.value;
  }

  async snapshot(): Promise<{ claude: ClaudeUsage | null; go: GoUsage | null }> {
    return { claude: this.claude, go: await this.fetchGo() };
  }
}
