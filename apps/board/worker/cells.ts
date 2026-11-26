export interface D1Database {
  prepare(sql: string): { bind(...v: unknown[]): { first<T>(): Promise<T | null>; run(): Promise<{ meta: { changes: number } }> } };
}

export interface Cell {
  email: string;
  pair_code: string | null;
  pair_expires: number | null;
  secret_hash: string | null;
  url: string | null;
  seen_at: number | null;
}

export type CellState =
  | { api: string }
  | { setup: { code: string; expires: number } }
  | { offline: { seen_at: number | null } };

const ONLINE_MS = 3 * 60_000;
const CODE_MS = 60 * 60_000;
const ALPHABET = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789";

const now = () => Date.now();

function code(): string {
  const b = crypto.getRandomValues(new Uint8Array(8));
  return Array.from(b, (x) => ALPHABET[x % ALPHABET.length]).join("");
}

function hex(b: ArrayBuffer | Uint8Array): string {
  return Array.from(new Uint8Array(b), (x) => x.toString(16).padStart(2, "0")).join("");
}

const sha256 = async (s: string) => hex(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(s)));

export async function cellState(db: D1Database, email: string): Promise<CellState> {
  const c = await db.prepare("select * from cells where email = ?").bind(email).first<Cell>();
  if (c?.secret_hash) {
    if (c.url && c.seen_at && now() - c.seen_at < ONLINE_MS) return { api: c.url };
    return { offline: { seen_at: c.seen_at } };
  }
  if (c?.pair_code && c.pair_expires && c.pair_expires > now()) return { setup: { code: c.pair_code, expires: c.pair_expires } };
  const fresh = { code: code(), expires: now() + CODE_MS };
  await db
    .prepare(
      "insert into cells (email, pair_code, pair_expires, created_at) values (?1, ?2, ?3, ?4) on conflict(email) do update set pair_code = ?2, pair_expires = ?3",
    )
    .bind(email, fresh.code, fresh.expires, now())
    .run();
  return { setup: fresh };
}

export async function forget(db: D1Database, email: string): Promise<void> {
  await db.prepare("update cells set secret_hash = null, url = null, seen_at = null, pair_code = null, pair_expires = null where email = ?").bind(email).run();
}

export async function pair(db: D1Database, pairCode: string): Promise<{ email: string; secret: string } | null> {
  const c = await db
    .prepare("select * from cells where pair_code = ? and pair_expires > ? and secret_hash is null")
    .bind(pairCode.trim().toUpperCase(), now())
    .first<Cell>();
  if (!c) return null;
  const secret = hex(crypto.getRandomValues(new Uint8Array(32)));
  await db
    .prepare("update cells set secret_hash = ?, pair_code = null, pair_expires = null where email = ?")
    .bind(await sha256(secret), c.email)
    .run();
  return { email: c.email, secret };
}

const TUNNEL = /^https:\/\/[a-z0-9-]+\.trycloudflare\.com$/;

export async function checkIn(db: D1Database, secret: string, url: string): Promise<boolean> {
  if (!TUNNEL.test(url)) return false;
  const r = await db.prepare("update cells set url = ?, seen_at = ? where secret_hash = ?").bind(url, now(), await sha256(secret)).run();
  return r.meta.changes === 1;
}
