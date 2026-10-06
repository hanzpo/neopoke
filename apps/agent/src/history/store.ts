// Episodic memory: every conversation turn, durable and searchable.
// Complements facts (lossy, semantic) with the raw record (exact, dated).
import type { DatabaseSync } from "node:sqlite";
import { openDb } from "../lib/db.ts";
import { toFtsQuery } from "../lib/fts.ts";

export type TurnRole = "user" | "assistant" | "system" | "worker";

export interface StoredTurn {
  id: number;
  room_id: string;
  thread: string; // per pi session; resets with the thread
  role: TurnRole;
  text: string;
  task_id: number | null;
  /** JSON array of chat-media ids for pictures sent with the turn */
  media: string | null;
  ts: string;
}

export interface Hit extends StoredTurn {
  /** neighbouring turns from the same thread for context */
  before: StoredTurn[];
  after: StoredTurn[];
}

export class HistoryStore {
  private db: DatabaseSync;

  constructor(path: string) {
    this.db = openDb(path);
    this.db.exec(`
      create table if not exists turns (
        id integer primary key autoincrement,
        room_id text not null,
        thread text not null,
        role text not null,
        text text not null,
        task_id integer,
        ts text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
      );
      create index if not exists turns_thread on turns(thread, id);
      create virtual table if not exists turns_fts using fts5(text, content='turns', content_rowid='id');
      create trigger if not exists turns_ai after insert on turns begin
        insert into turns_fts(rowid, text) values (new.id, new.text);
      end;
    `);
    const cols = this.db.prepare("pragma table_info(turns)").all() as { name: string }[];
    if (!cols.some((c) => c.name === "media")) this.db.exec("alter table turns add column media text");
  }

  add(roomId: string, thread: string, role: TurnRole, text: string, taskId?: number, media?: string[]): StoredTurn {
    return this.db
      .prepare("insert into turns (room_id, thread, role, text, task_id, media) values (?, ?, ?, ?, ?, ?) returning *")
      .get(roomId, thread, role, text.slice(0, 8000), taskId ?? null, media?.length ? JSON.stringify(media) : null) as unknown as StoredTurn;
  }

  /** The conversation in a room as Hanz saw it (his messages and neo's), oldest first. */
  roomTurns(roomId: string, limit = 100): StoredTurn[] {
    return (
      this.db
        .prepare("select * from turns where room_id = ? and role in ('user','assistant') order by id desc limit ?")
        .all(roomId, limit) as unknown as StoredTurn[]
    ).reverse();
  }

  /** What the apps show for a room: the conversation plus what recipes and the daemon
   *  posted into it (stored as system turns tagged with their source, e.g.
   *  "[recipe:swejobs] ..."), tag stripped. The manager's own "[system]" prompts stay out:
   *  they were never posted. */
  chatTurns(roomId: string, limit = 50): StoredTurn[] {
    const rows = this.db
      .prepare(
        "select * from turns where room_id = ? and (role in ('user','assistant') or (role = 'system' and (text like '[recipe:%' or text like '[daemon] %' or text like '[notice] %'))) order by id desc limit ?",
      )
      .all(roomId, limit) as unknown as StoredTurn[];
    return rows.reverse().map((t) => (t.role === "system" ? { ...t, text: t.text.replace(/^\[[^\]]+\] /, "") } : t));
  }

  /** The room Hanz last wrote in, for things that need a room to report to. */
  latestUserRoom(): string | undefined {
    return (
      this.db.prepare("select room_id from turns where role = 'user' order by id desc limit 1").get() as { room_id: string } | undefined
    )?.room_id;
  }

  count(): number {
    return (this.db.prepare("select count(*) as c from turns").get() as { c: number }).c;
  }

  /** FTS hits with +-1 neighbour turns for context. */
  search(query: string, limit = 30, context = 1): Hit[] {
    const match = toFtsQuery(query);
    if (!match) return [];
    const rows = this.db
      .prepare(`select t.* from turns_fts s join turns t on t.id = s.rowid where turns_fts match ? order by bm25(turns_fts) limit ?`)
      .all(match, limit) as unknown as StoredTurn[];
    const around = this.db.prepare("select * from turns where thread = ? and id > ? order by id asc limit ?");
    const before = this.db.prepare("select * from turns where thread = ? and id < ? order by id desc limit ?");
    return rows.map((t) => ({
      ...t,
      before: (before.all(t.thread, t.id, context) as unknown as StoredTurn[]).reverse(),
      after: around.all(t.thread, t.id, context) as unknown as StoredTurn[],
    }));
  }

  close() {
    this.db.close();
  }
}
