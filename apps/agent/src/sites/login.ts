// Self-login for websites. The daemon holds the credentials (secrets dir, neo-only) and
// drives the browser sidecar's scripted /login. Hanz approves the Duo push on his phone.
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import type { SettingsStore } from "../settings/store.ts";

export interface SiteSpec {
  site: string;
  hosts: string[];
  loginUrl: string;
  doneOrigin: string;
  /** Credential file to reuse when one account has separate service-provider sessions. */
  credentialsSite: string;
}

export function parseSites(entries: string[]): SiteSpec[] {
  return entries
    .map((e) => e.split("|").map((x) => x.trim()))
    .filter((p) => (p.length === 4 || p.length === 5) && p[0] && p[2].startsWith("http"))
    .map(([site, hosts, loginUrl, doneOrigin, credentialsSite]) => ({
      site,
      hosts: hosts
        .split(",")
        .map((h) => h.trim())
        .filter(Boolean),
      loginUrl,
      doneOrigin,
      credentialsSite: credentialsSite || site,
    }));
}

export class SiteLogin {
  private secretsDir: string;
  private settings: SettingsStore;
  private sidecar: string;
  private inflight = new Map<string, Promise<{ ok: boolean; message: string }>>();
  private notify: (text: string) => Promise<void>;

  constructor(opts: { secretsDir: string; settings: SettingsStore; sidecar: string; notify: (text: string) => Promise<void> }) {
    this.secretsDir = opts.secretsDir;
    this.settings = opts.settings;
    this.sidecar = opts.sidecar;
    this.notify = opts.notify;
  }

  sites(): SiteSpec[] {
    return parseSites(this.settings.get<string[]>("sites.logins"));
  }

  find(siteOrHost: string): SiteSpec | undefined {
    return this.sites().find((s) => s.site === siteOrHost || s.hosts.includes(siteOrHost));
  }

  hasCredentials(site: string): boolean {
    const spec = this.find(site);
    return existsSync(join(this.secretsDir, `site-${spec?.credentialsSite ?? site}.json`));
  }

  /** Log in (deduplicated: concurrent requests for the same site share one attempt). */
  login(siteOrHost: string): Promise<{ ok: boolean; message: string }> {
    const spec = this.find(siteOrHost);
    if (!spec) return Promise.resolve({ ok: false, message: `no login configured for ${siteOrHost} (sites.logins)` });
    const running = this.inflight.get(spec.site);
    if (running) return running;
    const p = this.run(spec).finally(() => this.inflight.delete(spec.site));
    this.inflight.set(spec.site, p);
    return p;
  }

  private async run(spec: SiteSpec): Promise<{ ok: boolean; message: string }> {
    const file = join(this.secretsDir, `site-${spec.credentialsSite}.json`);
    if (!existsSync(file))
      return {
        ok: false,
        message: `no credentials for ${spec.site}: Hanz has to create secrets/site-${spec.credentialsSite}.json`,
      };
    const creds = JSON.parse(readFileSync(file, "utf8")) as { username: string; password: string };
    // Most logins finish in ~5s with no push at all (Duo remembers the device), so stay quiet
    // unless the flow is still going after a while, which means it is waiting on Hanz.
    const pushHint = setTimeout(() => {
      void this.notify(`🔐 logging into ${spec.hosts[0]} as ${creds.username}. If Duo asks, approve the push on your phone.`).catch(
        () => {},
      );
    }, 15_000);
    let res: Response;
    try {
      res = await fetch(`${this.sidecar}/login`, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({
          url: spec.loginUrl,
          username: creds.username,
          password: creds.password,
          done_origin: spec.doneOrigin,
          timeout_s: 150,
        }),
        signal: AbortSignal.timeout(170_000),
      });
    } catch (e) {
      clearTimeout(pushHint);
      return { ok: false, message: `login to ${spec.hosts[0]} failed: sidecar unreachable (${(e as Error).message})` };
    } finally {
      clearTimeout(pushHint);
    }
    const data: any = await res.json().catch(() => ({}));
    const log: string[] = data.log ?? [];
    if (res.ok && data.ok) {
      console.log(`[sites] ${spec.site}: logged in (${data.elapsed_s}s)`);
      return { ok: true, message: `logged into ${spec.hosts[0]} (${data.elapsed_s}s)` };
    }
    console.error(`[sites] ${spec.site}: ${data.error}\n  ${log.join("\n  ")}`);
    return { ok: false, message: `login to ${spec.hosts[0]} failed: ${data.error ?? res.status}` };
  }
}
