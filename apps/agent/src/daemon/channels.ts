// Channels: the Matrix rooms the apps show as conversations. Each room is already its own
// neo session with its own history; this records which rooms those are, what to call
// them, and whether they notify. The main channel is neo itself; the others are where
// recipes post (swejobs, triage, D2L), and neo answers in them with that room's context.
import type { DatabaseSync } from "node:sqlite";
import { openDb } from "../lib/db.ts";
import type { SettingsStore } from "../settings/store.ts";

export interface Channel {
  room_id: string;
  name: string;
  kind: string;
  muted: number;
  position: number;
}

/** The specialised channels: the setting each recipe reads its room from, and how to show it. */
export const CHANNELS = [
  { kind: "swejobs", name: "SWE jobs", setting: "swejobs.room", topic: "New SWE and quant internship postings" },
  { kind: "inbox", name: "Inbox", setting: "inbox.room", topic: "Email that needs you now" },
  { kind: "school", name: "School", setting: "school.room", topic: "D2L deadlines and coursework" },
] as const;

export class ChannelStore {
  private db: DatabaseSync;

  constructor(path: string) {
    this.db = openDb(path);
    this.db.exec(`
      create table if not exists channels (
        room_id text primary key,
        name text not null,
        kind text not null unique,
        muted integer not null default 0,
        position integer not null default 0
      );
    `);
  }

  list(): Channel[] {
    return this.db.prepare("select * from channels order by position, rowid").all() as unknown as Channel[];
  }

  get(roomId: string): Channel | undefined {
    return this.db.prepare("select * from channels where room_id = ?").get(roomId) as unknown as Channel | undefined;
  }

  byKind(kind: string): Channel | undefined {
    return this.db.prepare("select * from channels where kind = ?").get(kind) as unknown as Channel | undefined;
  }

  add(kind: string, roomId: string, name: string, position: number) {
    this.db
      .prepare("insert into channels (room_id, name, kind, position) values (?, ?, ?, ?) on conflict(kind) do update set room_id = excluded.room_id")
      .run(roomId, name, kind, position);
  }

  setMuted(roomId: string, muted: boolean): boolean {
    return Number(this.db.prepare("update channels set muted = ? where room_id = ?").run(muted ? 1 : 0, roomId).changes) > 0;
  }

  close() {
    this.db.close();
  }
}

/** Give every channel a room: register the main one and any a recipe already posts to,
 *  create the rest (inviting Hanz), and point the recipes' settings at them. Idempotent. */
export async function ensureChannels(
  store: ChannelStore,
  settings: Pick<SettingsStore, "get" | "set">,
  mainRoom: string | undefined,
  createRoom: (name: string, topic: string) => Promise<string>,
): Promise<void> {
  if (mainRoom && !store.byKind("main")) store.add("main", mainRoom, "neo", 0);
  for (const [i, c] of CHANNELS.entries()) {
    if (store.byKind(c.kind)) continue;
    let room = settings.get<string>(c.setting);
    // A recipe still posting into another channel's room (usually main) gets a room of its own.
    if (!room || store.get(room)) {
      room = await createRoom(c.name, c.topic);
      settings.set(c.setting, room);
    }
    store.add(c.kind, room, c.name, i + 1);
  }
}
