// Long-lived tokens for Hanz's own devices (the iOS app). A device is paired from the
// board while signed in with Google; afterwards it presents its token instead of a
// Google ID token. Only a hash is stored, and any device can be revoked.
import { createHash, randomBytes } from "node:crypto";
import type { DatabaseSync } from "node:sqlite";
import { openDb } from "../lib/db.ts";

export interface Device {
  id: number;
  name: string;
  created_at: string;
  last_seen: string | null;
  revoked: number;
}

export const DEVICE_PREFIX = "dev_";
const hash = (token: string) => createHash("sha256").update(token).digest("hex");

export class DeviceStore {
  private db: DatabaseSync;

  constructor(path: string) {
    this.db = openDb(path);
    this.db.exec(`
      create table if not exists board_devices (
        id integer primary key autoincrement,
        name text not null,
        token_hash text not null unique,
        created_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
        last_seen text,
        revoked integer not null default 0
      );
    `);
  }

  /** A new device token. Returned once; only its hash is kept. */
  pair(name: string): { id: number; token: string } {
    const token = DEVICE_PREFIX + randomBytes(32).toString("base64url");
    const r = this.db
      .prepare("insert into board_devices (name, token_hash) values (?, ?) returning id")
      .get(name.slice(0, 80) || "device", hash(token)) as { id: number };
    return { id: r.id, token };
  }

  /** The device a token belongs to, if it is live; records when it was last used. */
  verify(token: string): Device | null {
    if (!token.startsWith(DEVICE_PREFIX)) return null;
    const d = this.db.prepare("select * from board_devices where token_hash = ? and revoked = 0").get(hash(token)) as unknown as
      Device | undefined;
    if (!d) return null;
    this.db.prepare("update board_devices set last_seen = strftime('%Y-%m-%dT%H:%M:%fZ','now') where id = ?").run(d.id);
    return d;
  }

  list(): Device[] {
    return this.db
      .prepare("select id, name, created_at, last_seen, revoked from board_devices order by id desc")
      .all() as unknown as Device[];
  }

  revoke(id: number): boolean {
    return Number(this.db.prepare("update board_devices set revoked = 1 where id = ?").run(id).changes) > 0;
  }

  close() {
    this.db.close();
  }
}
