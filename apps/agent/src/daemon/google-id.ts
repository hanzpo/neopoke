// Verify a Google Sign-In ID token (RS256 JWT) against Google's published keys,
// for the agents board. No dependencies: node:crypto does the signature check.
import { createPublicKey, createVerify, type JsonWebKeyInput } from "node:crypto";

const CERTS_URL = "https://www.googleapis.com/oauth2/v3/certs";
const ISSUERS = new Set(["https://accounts.google.com", "accounts.google.com"]);

export interface GoogleIdentity {
  email: string;
  name?: string;
  picture?: string;
}

type Jwk = JsonWebKeyInput["key"] & { kid: string };

export class GoogleIdVerifier {
  private keys = new Map<string, Jwk>();
  private fetchedAt = 0;
  private clientId: string;
  private allowedEmails: string[];
  private fetchImpl: typeof fetch;
  private now: () => number;

  constructor(clientId: string, allowedEmails: string[], fetchImpl: typeof fetch = fetch, now: () => number = Date.now) {
    this.clientId = clientId;
    this.allowedEmails = allowedEmails.map((e) => e.toLowerCase());
    this.fetchImpl = fetchImpl;
    this.now = now;
  }

  private async key(kid: string): Promise<Jwk | undefined> {
    // Google rotates keys roughly daily; refetch hourly, or at once on an unknown kid.
    if (!this.keys.has(kid) || this.now() - this.fetchedAt > 3_600_000) {
      const res = await this.fetchImpl(CERTS_URL);
      if (!res.ok) throw new Error(`google certs: ${res.status}`);
      const body = (await res.json()) as { keys: Jwk[] };
      this.keys = new Map(body.keys.map((k) => [k.kid, k]));
      this.fetchedAt = this.now();
    }
    return this.keys.get(kid);
  }

  /** The signed-in identity, or null if the token is invalid, expired, or not an allowed email. */
  async verify(token: string): Promise<GoogleIdentity | null> {
    const parts = token.split(".");
    if (parts.length !== 3) return null;
    const [h, p, sig] = parts as [string, string, string];
    let header: { alg?: string; kid?: string };
    let claims: Record<string, any>;
    try {
      header = JSON.parse(Buffer.from(h, "base64url").toString("utf8"));
      claims = JSON.parse(Buffer.from(p, "base64url").toString("utf8"));
    } catch {
      return null;
    }
    if (header.alg !== "RS256" || !header.kid) return null;
    const jwk = await this.key(header.kid);
    if (!jwk) return null;
    const ok = createVerify("RSA-SHA256")
      .update(`${h}.${p}`)
      .verify(createPublicKey({ key: jwk, format: "jwk" }), Buffer.from(sig, "base64url"));
    if (!ok) return null;
    const nowSec = this.now() / 1000;
    if (!ISSUERS.has(claims.iss) || claims.aud !== this.clientId) return null;
    if (typeof claims.exp !== "number" || claims.exp < nowSec - 60) return null;
    if (claims.email_verified !== true || !this.allowedEmails.includes(String(claims.email).toLowerCase())) return null;
    return { email: claims.email, name: claims.name, picture: claims.picture };
  }
}
