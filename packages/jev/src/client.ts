import type { Answers, JevResponse, JevState, Questions } from "./types.ts";

export interface JevClientOptions {
  apiKey?: string;
  baseUrl?: string;
  model?: string;
  fetch?: typeof fetch;
  /** retries on 429/529 */
  maxRetries?: number;
  timeoutMs?: number;
}

export interface EvaluateResult<Qs extends Questions> {
  answers: Answers<Qs>;
  usage: JevResponse<Qs>["usage"];
  latencyMs: number;
  model: string;
}

export class JevError extends Error {
  status?: number;
  body?: unknown;
  constructor(message: string, status?: number, body?: unknown) {
    super(message);
    this.name = "JevError";
    this.status = status;
    this.body = body;
  }
}

export class JevClient {
  private apiKey: string;
  private baseUrl: string;
  private model: string;
  private fetchImpl: typeof fetch;
  private maxRetries: number;
  private timeoutMs: number;

  constructor(opts: JevClientOptions = {}) {
    this.apiKey = opts.apiKey ?? process.env.TYPESAFE_API_KEY ?? "";
    this.baseUrl = (opts.baseUrl ?? process.env.TYPESAFE_BASE_URL ?? "https://api.typesafe.ai").replace(/\/$/, "");
    this.model = opts.model ?? "jev-latest";
    this.fetchImpl = opts.fetch ?? fetch;
    this.maxRetries = opts.maxRetries ?? 3;
    this.timeoutMs = opts.timeoutMs ?? 10_000;
  }

  get configured(): boolean {
    return this.apiKey.length > 0;
  }

  async evaluate<Qs extends Questions>(state: JevState, questions: Qs): Promise<EvaluateResult<Qs>> {
    if (!this.configured) throw new JevError("TYPESAFE_API_KEY is not set");
    const body = JSON.stringify({ state, model: this.model, questions });
    const started = Date.now();
    let attempt = 0;
    for (;;) {
      const ctrl = new AbortController();
      const timer = setTimeout(() => ctrl.abort(), this.timeoutMs);
      let res: Response;
      try {
        res = await this.fetchImpl(`${this.baseUrl}/v1/systemone`, {
          method: "POST",
          headers: { "content-type": "application/json", authorization: `Bearer ${this.apiKey}` },
          body,
          signal: ctrl.signal,
        });
      } catch (err) {
        clearTimeout(timer);
        if (attempt++ < this.maxRetries) {
          await sleep(backoff(attempt));
          continue;
        }
        throw new JevError(`jev request failed: ${(err as Error).message}`);
      }
      clearTimeout(timer);
      if (res.status === 429 || res.status === 529) {
        if (attempt++ < this.maxRetries) {
          await sleep(backoff(attempt));
          continue;
        }
      }
      if (!res.ok) {
        const text = await res.text().catch(() => "");
        throw new JevError(`jev ${res.status}: ${text.slice(0, 300)}`, res.status, text);
      }
      const json = (await res.json()) as JevResponse<Qs>;
      return { answers: json.answers, usage: json.usage, latencyMs: Date.now() - started, model: json.model };
    }
  }
}

function backoff(attempt: number): number {
  return Math.min(4000, 250 * 2 ** attempt) + Math.random() * 100;
}
function sleep(ms: number): Promise<void> {
  return new Promise((r) => setTimeout(r, ms));
}
