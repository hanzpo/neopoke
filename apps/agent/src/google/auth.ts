// Google OAuth for the daemon. Holds the refresh token in the secrets dir and mints
// short-lived access tokens on demand. Only the daemon (user `neo`) can read this
// directory; workers ask the daemon's API instead of touching Google directly.
import { readFileSync, writeFileSync, existsSync } from "node:fs";
import { join } from "node:path";

export const GOOGLE_SCOPES = [
  "https://www.googleapis.com/auth/gmail.readonly",
  "https://www.googleapis.com/auth/gmail.compose",
  "https://www.googleapis.com/auth/calendar.events",
];

export interface ClientFile {
  client_id: string;
  client_secret: string;
}
export interface TokenFile {
  refresh_token: string;
  access_token?: string;
  /** epoch ms when access_token stops being valid */
  expiry?: number;
  scopes?: string[];
}

export class GoogleAuthError extends Error {
  status: number;
  constructor(message: string, status = 503) {
    super(message);
    this.name = "GoogleAuthError";
    this.status = status;
  }
}

/** Reads Google's downloaded OAuth client JSON (Desktop app type). */
export function readClientFile(path: string): ClientFile {
  const raw = JSON.parse(readFileSync(path, "utf8"));
  const c = raw.installed ?? raw.web ?? raw;
  if (!c.client_id || !c.client_secret) throw new GoogleAuthError(`no client_id/client_secret in ${path}`);
  return { client_id: c.client_id, client_secret: c.client_secret };
}

export class GoogleAuth {
  readonly clientPath: string;
  readonly tokenPath: string;
  private inflight: Promise<string> | null = null;

  constructor(secretsDir: string) {
    this.clientPath = join(secretsDir, "google-client.json");
    this.tokenPath = join(secretsDir, "google-token.json");
  }

  get configured(): boolean {
    return existsSync(this.clientPath) && existsSync(this.tokenPath);
  }

  scopes(): string[] {
    try {
      return (JSON.parse(readFileSync(this.tokenPath, "utf8")) as TokenFile).scopes ?? [];
    } catch {
      return [];
    }
  }

  /** A valid access token, refreshed when within 60s of expiry. Serialized so concurrent callers share one refresh. */
  token(): Promise<string> {
    if (!this.configured)
      return Promise.reject(new GoogleAuthError("google not connected: run the consent script and install the token file"));
    const t = JSON.parse(readFileSync(this.tokenPath, "utf8")) as TokenFile;
    if (t.access_token && t.expiry && t.expiry - Date.now() > 60_000) return Promise.resolve(t.access_token);
    if (!this.inflight) this.inflight = this.refresh(t).finally(() => (this.inflight = null));
    return this.inflight;
  }

  private async refresh(t: TokenFile): Promise<string> {
    const client = readClientFile(this.clientPath);
    const res = await fetch("https://oauth2.googleapis.com/token", {
      method: "POST",
      headers: { "content-type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({
        client_id: client.client_id,
        client_secret: client.client_secret,
        refresh_token: t.refresh_token,
        grant_type: "refresh_token",
      }),
    });
    const data: any = await res.json().catch(() => ({}));
    if (!res.ok || !data.access_token) {
      throw new GoogleAuthError(
        `google token refresh failed (${res.status}): ${data.error_description ?? data.error ?? "unknown"}. Re-run the consent script if the grant was revoked.`,
        502,
      );
    }
    const next: TokenFile = { ...t, access_token: data.access_token, expiry: Date.now() + Number(data.expires_in ?? 3600) * 1000 };
    writeFileSync(this.tokenPath, JSON.stringify(next, null, 2), { mode: 0o600 });
    return next.access_token!;
  }

  /** Authenticated JSON request against a Google API. */
  async api<T = any>(url: string, init: RequestInit = {}): Promise<T> {
    const token = await this.token();
    const res = await fetch(url, {
      ...init,
      headers: { ...(init.headers as Record<string, string> | undefined), authorization: `Bearer ${token}` },
    });
    const body: any = await res.json().catch(() => ({}));
    if (!res.ok)
      throw new GoogleAuthError(
        `google api ${res.status}: ${body.error?.message ?? res.statusText}`,
        res.status === 401 || res.status === 403 ? 502 : 502,
      );
    return body as T;
  }
}
