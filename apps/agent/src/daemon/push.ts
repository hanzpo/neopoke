// Push notifications for the iOS app, straight to APNs. Token auth: an ES256 JWT
// signed with the .p8 key from the Apple developer portal, sent over HTTP/2 with only
// node built-ins. Off unless $NEOPOKE_HOME/apns.json exists:
//   { "keyId": "ABC123DEFG", "teamId": "RJ86S4S435", "keyPath": "/home/neo/.neopoke/secrets/apns.p8",
//     "bundleId": "com.hanzpo.agents" }
import { connect, type ClientHttp2Session } from "node:http2";
import { createPrivateKey, sign, type KeyObject } from "node:crypto";
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";

export interface ApnsConfig {
  keyId: string;
  teamId: string;
  keyPath: string;
  bundleId: string;
}

export interface PushMessage {
  title: string;
  body: string;
  /** groups notifications on the lock screen */
  thread?: string;
  /** extra keys the app reads when the notification is tapped */
  data?: Record<string, unknown>;
}

export interface PushTarget {
  token: string;
  /** development (Xcode) builds get sandbox tokens, which only the sandbox host accepts */
  sandbox: boolean;
}

export interface PushResult {
  status: number;
  reason?: string;
}

const b64url = (b: Buffer | string) => Buffer.from(b).toString("base64url");

export class Apns {
  private key: KeyObject;
  private jwt?: { token: string; at: number };
  private sessions = new Map<string, ClientHttp2Session>();
  private cfg: ApnsConfig;

  constructor(cfg: ApnsConfig) {
    this.cfg = cfg;
    this.key = createPrivateKey(readFileSync(cfg.keyPath, "utf8"));
  }

  /** The configured sender, or null (and one log line) when push isn't set up. */
  static load(home: string): Apns | null {
    const file = join(home, "apns.json");
    if (!existsSync(file)) {
      console.log(`[push] off (${file} not found)`);
      return null;
    }
    try {
      return new Apns(JSON.parse(readFileSync(file, "utf8")) as ApnsConfig);
    } catch (e) {
      console.error("[push] off:", (e as Error).message);
      return null;
    }
  }

  /** APNs wants a token under an hour old and rejects ones minted too often. */
  bearer(now = Date.now()): string {
    if (this.jwt && now - this.jwt.at < 50 * 60_000) return this.jwt.token;
    const head = b64url(JSON.stringify({ alg: "ES256", kid: this.cfg.keyId }));
    const claims = b64url(JSON.stringify({ iss: this.cfg.teamId, iat: Math.floor(now / 1000) }));
    const sig = sign("sha256", Buffer.from(`${head}.${claims}`), { key: this.key, dsaEncoding: "ieee-p1363" });
    this.jwt = { token: `${head}.${claims}.${b64url(sig)}`, at: now };
    return this.jwt.token;
  }

  private session(sandbox: boolean): ClientHttp2Session {
    const host = sandbox ? "https://api.sandbox.push.apple.com" : "https://api.push.apple.com";
    const live = this.sessions.get(host);
    if (live && !live.closed && !live.destroyed) return live;
    const s = connect(host);
    s.on("error", () => this.sessions.delete(host));
    s.on("close", () => this.sessions.delete(host));
    // Don't hold the process open between pushes.
    s.unref();
    this.sessions.set(host, s);
    return s;
  }

  send(to: PushTarget, msg: PushMessage): Promise<PushResult> {
    const payload = JSON.stringify({
      aps: { alert: { title: msg.title, body: msg.body }, sound: "default", ...(msg.thread ? { "thread-id": msg.thread } : {}) },
      ...msg.data,
    });
    return new Promise((resolve, reject) => {
      const req = this.session(to.sandbox).request({
        ":method": "POST",
        ":path": `/3/device/${to.token}`,
        authorization: `bearer ${this.bearer()}`,
        "apns-topic": this.cfg.bundleId,
        "apns-push-type": "alert",
        "apns-priority": "10",
        "content-type": "application/json",
      });
      req.setTimeout(10_000, () => req.close());
      let status = 0;
      let raw = "";
      req.on("response", (h) => (status = Number(h[":status"])));
      req.on("data", (c) => (raw += c));
      req.on("end", () => {
        let reason: string | undefined;
        try {
          reason = raw ? (JSON.parse(raw) as { reason?: string }).reason : undefined;
        } catch {}
        resolve({ status, reason });
      });
      req.on("error", reject);
      // A timed-out request is closed without ever ending; settle it rather than hang.
      req.on("close", () => resolve({ status, reason: status ? undefined : "Timeout" }));
      req.end(payload);
    });
  }
}

/** APNs answers that mean the token will never work again. */
export const deadToken = (r: PushResult) => r.status === 410 || r.reason === "BadDeviceToken" || r.reason === "Unregistered";

interface PushDevices {
  pushTargets(): PushTarget[];
  clearPush(token: string): void;
}

/** Fans a notification out to every device with a push token. Never throws. */
export class Pusher {
  private apns: Pick<Apns, "send"> | null;
  private devices: () => PushDevices | undefined;

  constructor(apns: Pick<Apns, "send"> | null, devices: () => PushDevices | undefined) {
    this.apns = apns;
    this.devices = devices;
  }

  async notify(msg: PushMessage): Promise<void> {
    const devices = this.devices();
    if (!this.apns || !devices) return;
    const body = msg.body.length > 200 ? msg.body.slice(0, 199).trimEnd() + "…" : msg.body;
    await Promise.all(
      devices.pushTargets().map(async (to) => {
        try {
          const r = await this.apns!.send(to, { ...msg, body });
          if (deadToken(r)) devices.clearPush(to.token);
          else if (r.status !== 200) console.error(`[push] ${r.status} ${r.reason ?? ""}`);
        } catch (e) {
          console.error("[push] send failed:", (e as Error).message);
        }
      }),
    );
  }
}
