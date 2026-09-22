import { DatabaseSync } from "node:sqlite";

/** Open the shared SQLite file. Several processes write it (daemon, recipes), so
 *  wait for a busy lock instead of failing, and use WAL so readers never block. */
export function openDb(path: string): DatabaseSync {
  const db = new DatabaseSync(path);
  db.exec("pragma busy_timeout = 5000; pragma journal_mode = wal;");
  return db;
}
