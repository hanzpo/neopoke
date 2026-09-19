// Facts about Hanz, in SQLite with FTS5. Superseding keeps history: an old
// fact is never deleted, it points at the fact that replaced it.
import { DatabaseSync } from "node:sqlite";

export type FactKind = "preference" | "fact" | "goal" | "ephemeral";

export interface Fact {
  id: number;
  text: string;
  kind: FactKind;
  source: string; // "auto" | "tool" | room id etc.
  created_at: string;
  superseded_by: number | null;
  retired_at: string | null;
  expires_at: string | null;
}

export class MemoryStore {
  private db: DatabaseSync;

  constructor(path: string) {
    this.db = new DatabaseSync(path);
    this.db.exec(`
      pragma journal_mode = wal;
      create table if not exists facts (
        id integer primary key autoincrement,
        text text not null,
        kind text not null,
        source text not null default 'auto',
        created_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
        superseded_by integer references facts(id),
        retired_at text,
        expires_at text
      );
      create virtual table if not exists facts_fts using fts5(text, content='facts', content_rowid='id');
      create trigger if not exists facts_ai after insert on facts begin
        insert into facts_fts(rowid, text) values (new.id, new.text);
      end;
      create trigger if not exists facts_ad after delete on facts begin
        insert into facts_fts(facts_fts, rowid, text) values ('delete', old.id, old.text);
      end;
    `);
  }

  insert(text: string, kind: FactKind, source = "auto", ttlDays?: number): Fact {
    const expires = ttlDays ? new Date(Date.now() + ttlDays * 86_400_000).toISOString() : null;
    return this.db.prepare("insert into facts (text, kind, source, expires_at) values (?, ?, ?, ?) returning *").get(text.trim(), kind, source, expires) as unknown as Fact;
  }

  get(id: number): Fact | undefined {
    return this.db.prepare("select * from facts where id = ?").get(id) as unknown as Fact | undefined;
  }

  supersede(oldId: number, newId: number) {
    this.db.prepare("update facts set superseded_by = ? where id = ? and superseded_by is null").run(newId, oldId);
  }

  /** Forget = retire without a replacement. History is kept. */
  forget(id: number): boolean {
    const r = this.db.prepare("update facts set retired_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') where id = ? and superseded_by is null and retired_at is null").run(id);
    return Number(r.changes) > 0;
  }

  /** Live facts only: not superseded, not expired. */
  live(limit = 200): Fact[] {
    return this.db
      .prepare("select * from facts where superseded_by is null and retired_at is null and (expires_at is null or expires_at > strftime('%Y-%m-%dT%H:%M:%fZ','now')) order by id desc limit ?")
      .all(limit) as unknown as Fact[];
  }

  count(): number {
    return (this.db.prepare("select count(*) as c from facts where superseded_by is null and retired_at is null and (expires_at is null or expires_at > strftime('%Y-%m-%dT%H:%M:%fZ','now'))").get() as { c: number }).c;
  }

  /** Full-text candidates for a free-text query. Tolerant: builds an OR query from the query's words. */
  search(query: string, limit = 20): Fact[] {
    const match = toFtsQuery(query);
    if (!match) return [];
    return this.db
      .prepare(
        `select f.* from facts_fts s join facts f on f.id = s.rowid
         where facts_fts match ? and f.superseded_by is null and f.retired_at is null
           and (f.expires_at is null or f.expires_at > strftime('%Y-%m-%dT%H:%M:%fZ','now'))
         order by bm25(facts_fts) limit ?`,
      )
      .all(match, limit) as unknown as Fact[];
  }

  close() {
    this.db.close();
  }
}

const STOP = new Set(["the", "and", "for", "that", "this", "with", "you", "your", "are", "was", "have", "has", "not", "but", "can", "what", "how", "why", "when", "does", "did", "its", "it's", "about", "just", "like", "from", "into", "than", "then", "them", "they", "will", "would", "should", "could", "there", "here", "also", "some", "any", "all", "one", "out", "get", "got", "make", "made", "want", "need", "know", "think", "thing", "things", "yeah", "okay", "lol", "btw"]);

/** Words >=3 chars, minus stopwords, quoted and OR-joined for FTS5. */
export function toFtsQuery(text: string, max = 12): string {
  const words = Array.from(new Set(text.toLowerCase().match(/[a-z0-9][a-z0-9'+#.-]{2,}/g) ?? []))
    .map((w) => w.replace(/^[.'-]+|[.'-]+$/g, ""))
    .filter((w) => w.length >= 3 && !STOP.has(w))
    .slice(0, max);
  return words.map((w) => `"${w.replace(/"/g, "")}"`).join(" OR ");
}
