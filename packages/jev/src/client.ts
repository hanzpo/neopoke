import type { Answers, JevResponse, JevState, Questions } from "./types.ts";

export interface JevClientOptions {
  apiKey?: string;
  baseUrl?: string;
  model?: string;
  fetch?: typeof fetch;
  /** retries on 429/502/503/504/529 and network/timeout errors */
  maxRetries?: number;
  timeoutMs?: number;
  /** consecutive failures before opening circuit breaker (default 3; 0 disables) */
  circuitBreakerThreshold?: number;
  /** circuit breaker cooldown duration in ms (default 60_000) */
  circuitBreakerCooldownMs?: number;
  now?: () => number;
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

const RETRYABLE_STATUS = new Set([429, 502, 503, 504, 529]);
const MAX_RETRY_AFTER_MS = 10_000;

export class JevClient {
  private apiKey: string;
  private baseUrl: string;
  private model: string;
  private fetchImpl: typeof fetch;
  private maxRetries: number;
  private timeoutMs: number;
  private circuitBreakerThreshold: number;
  private circuitBreakerCooldownMs: number;
  private now: () => number;
  private consecutiveFailures = 0;
  private circuitOpenUntil = 0;

  constructor(opts: JevClientOptions = {}) {
    this.apiKey = opts.apiKey ?? process.env.TYPESAFE_API_KEY ?? "";
    this.baseUrl = (opts.baseUrl ?? process.env.TYPESAFE_BASE_URL ?? "https://api.typesafe.ai").replace(/\/$/, "");
    this.model = opts.model ?? "jev-latest";
    this.fetchImpl = opts.fetch ?? fetch;
    this.maxRetries = opts.maxRetries ?? 3;
    this.timeoutMs = opts.timeoutMs ?? 10_000;
    this.circuitBreakerThreshold = opts.circuitBreakerThreshold ?? 3;
    this.circuitBreakerCooldownMs = opts.circuitBreakerCooldownMs ?? 60_000;
    this.now = opts.now ?? Date.now;
  }

  get configured(): boolean {
    return this.apiKey.length > 0;
  }

  private recordSuccess(): void {
    this.consecutiveFailures = 0;
    this.circuitOpenUntil = 0;
  }

  private recordFailure(): void {
    if (this.circuitBreakerThreshold <= 0) return;
    this.consecutiveFailures++;
    if (this.consecutiveFailures >= this.circuitBreakerThreshold) {
      this.circuitOpenUntil = this.now() + this.circuitBreakerCooldownMs;
    }
  }

  async evaluate<Qs extends Questions>(state: JevState, questions: Qs): Promise<EvaluateResult<Qs>> {
    if (!this.configured) throw new JevError("TYPESAFE_API_KEY is not set");
    if (this.circuitBreakerThreshold > 0 && this.now() < this.circuitOpenUntil) {
      throw new JevError("jev circuit breaker open (recent failures)");
    }
    const body = JSON.stringify({ state, model: this.model, questions });
    const started = this.now();
    let attempt = 0;
    for (;;) {
      const ctrl = new AbortController();
      const timer = setTimeout(() => ctrl.abort(), this.timeoutMs);
      let retryDelay: number | null = null;
      try {
        const res = await this.fetchImpl(`${this.baseUrl}/v1/systemone`, {
          method: "POST",
          headers: { "content-type": "application/json", authorization: `Bearer ${this.apiKey}` },
          body,
          signal: ctrl.signal,
        });
        if (RETRYABLE_STATUS.has(res.status) && attempt < this.maxRetries) {
          attempt++;
          retryDelay = parseRetryAfter(res.headers.get("retry-after"), this.now) ?? backoff(attempt);
          await res.body?.cancel().catch(() => {});
        } else if (!res.ok) {
          const text = await res.text().catch(() => "");
          if (res.status >= 500 || RETRYABLE_STATUS.has(res.status)) this.recordFailure();
          throw new JevError(`jev ${res.status}: ${text.slice(0, 300)}`, res.status, text);
        } else {
          const json = (await res.json()) as JevResponse<Qs>;
          this.recordSuccess();
          return { answers: json.answers, usage: json.usage, latencyMs: this.now() - started, model: json.model };
        }
      } catch (err) {
        if (err instanceof JevError) throw err;
        if (attempt < this.maxRetries) {
          attempt++;
          retryDelay = backoff(attempt);
        } else {
          this.recordFailure();
          throw new JevError(`jev request failed: ${(err as Error).message}`);
        }
      } finally {
        clearTimeout(timer);
      }
      if (retryDelay !== null) {
        await sleep(retryDelay);
      }
    }
  }
}

function parseRetryAfter(value: string | null, now: () => number): number | null {
  if (!value) return null;
  const trimmed = value.trim();
  if (/^\d+$/.test(trimmed)) {
    return Math.max(0, Math.min(MAX_RETRY_AFTER_MS, Number(trimmed) * 1000));
  }
  const at = Date.parse(trimmed);
  if (!Number.isNaN(at)) {
    return Math.max(0, Math.min(MAX_RETRY_AFTER_MS, at - now()));
  }
  return null;
}

function backoff(attempt: number): number {
  return Math.min(4000, 250 * 2 ** attempt) + Math.random() * 100;
}
function sleep(ms: number): Promise<void> {
  return new Promise((r) => setTimeout(r, ms));
}
