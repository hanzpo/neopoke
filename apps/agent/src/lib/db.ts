import { DatabaseSync } from "node:sqlite";

const SQLITE_BUSY = 5;
const BUSY_RETRY_DELAYS_MS = [100, 250, 500] as const;

/** Retry only SQLite lock contention. busy_timeout handles ordinary short waits;
 *  these bounded retries cover a writer which outlives one timeout. */
export function retrySqliteBusy<T>(operation: () => T, delaysMs: readonly number[] = BUSY_RETRY_DELAYS_MS): T {
  for (let attempt = 0; ; attempt++) {
    try {
      return operation();
    } catch (error) {
      if (!isSqliteBusy(error) || attempt >= delaysMs.length) throw error;
      Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, delaysMs[attempt]);
    }
  }
}

function isSqliteBusy(error: unknown): boolean {
  if (!error || typeof error !== "object" || !("errcode" in error) || typeof error.errcode !== "number") return false;
  return (error.errcode & 0xff) === SQLITE_BUSY;
}

/** Open the shared SQLite file. Several processes write it (daemon, recipes), so
 *  wait for a busy lock instead of failing, and use WAL so readers never block. */
export function openDb(path: string): DatabaseSync {
  const db = new DatabaseSync(path);
  try {
    db.exec("pragma busy_timeout = 5000");
    retrySqliteBusy(() => db.exec("pragma journal_mode = wal"));
    return db;
  } catch (error) {
    db.close();
    throw error;
  }
}
