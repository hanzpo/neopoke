// Episodic memory: every conversation turn, durable and searchable.
// Complements facts (lossy, semantic) with the raw record (exact, dated).
import { DatabaseSync } from "node:sqlite";

export type TurnRole = "user" | "assistant" | "system" | "worker";

export interface StoredTurn {
  id: number;
  room_id: string;
  thread: string; // per pi session; resets with the thread
  role: TurnRole;
  text: string;
  task_id: number | null;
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
    this.db = new DatabaseSync(path);
    this.db.exec(`
      pragma journal_mode = wal;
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
  }

  add(roomId: string, thread: string, role: TurnRole, text: string, taskId?: number): StoredTurn {
    return this.db
      .prepare("insert into turns (room_id, thread, role, text, task_id) values (?, ?, ?, ?, ?) returning *")
      .get(roomId, thread, role, text.slice(0, 8000), taskId ?? null) as unknown as StoredTurn;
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

const STOP = new Set(["the", "and", "for", "that", "this", "with", "you", "your", "are", "was", "have", "has", "not", "but", "can", "what", "how", "why", "when", "does", "did", "its", "about", "just", "like", "from", "into", "than", "then", "them", "they", "will", "would", "should", "could", "there", "here", "also", "some", "any", "all", "one", "out", "get", "got", "make", "made", "want", "need", "know", "think", "thing", "things", "yeah", "okay", "lol", "btw", "did", "say", "said", "talk", "talked", "discuss", "discussed", "week", "last", "ago", "earlier", "yesterday", "remember"]);

export function toFtsQuery(text: string, max = 12): string {
  const words = Array.from(new Set(text.toLowerCase().match(/[a-z0-9][a-z0-9'+#.-]{2,}/g) ?? []))
    .map((w) => w.replace(/^[.'-]+|[.'-]+$/g, ""))
    .filter((w) => w.length >= 3 && !STOP.has(w))
    .slice(0, max);
  return words.map((w) => `"${w.replace(/"/g, "")}"`).join(" OR ");
}
