import test from "node:test";
import assert from "node:assert/strict";
import { retrySqliteBusy } from "../src/lib/db.ts";

function sqliteError(errcode: number, message: string): Error & { errcode: number } {
  return Object.assign(new Error(message), { errcode });
}

test("SQLite busy operations are retried and eventually succeed", () => {
  let attempts = 0;
  const result = retrySqliteBusy(() => {
    attempts++;
    if (attempts < 3) throw sqliteError(attempts === 1 ? 5 : 261, "database is locked");
    return "done";
  }, [0, 0, 0]);

  assert.equal(result, "done");
  assert.equal(attempts, 3);
});

test("SQLite busy retries are bounded", () => {
  let attempts = 0;
  const busy = sqliteError(5, "database is locked");

  assert.throws(
    () =>
      retrySqliteBusy(() => {
        attempts++;
        throw busy;
      }, [0, 0]),
    (error) => error === busy,
  );
  assert.equal(attempts, 3);
});

test("non-contention SQLite errors are not retried", () => {
  let attempts = 0;
  const corrupt = sqliteError(11, "database disk image is malformed");

  assert.throws(
    () =>
      retrySqliteBusy(() => {
        attempts++;
        throw corrupt;
      }),
    (error) => error === corrupt,
  );
  assert.equal(attempts, 1);
});
