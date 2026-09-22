import { test } from "node:test";
import assert from "node:assert/strict";
import { toBody, toEventTime, defaultEnd, toOut } from "../src/google/calendar.ts";

test("all-day events use date, timed events use dateTime with Toronto tz", () => {
  assert.deepEqual(toEventTime("2026-09-29"), { date: "2026-09-29" });
  const t = toEventTime("2026-09-29T23:59:00-04:00");
  assert.equal(t.dateTime, "2026-09-30T03:59:00.000Z");
  assert.equal(t.timeZone, "America/Toronto");
  assert.throws(() => toEventTime("tomorrow"));
});

test("defaultEnd is +1h for timed, same day for all-day", () => {
  assert.equal(defaultEnd("2026-09-29"), "2026-09-29");
  assert.equal(defaultEnd("2026-09-29T10:00:00Z"), "2026-09-29T11:00:00.000Z");
});

test("toBody carries reminders and the neo key", () => {
  const b: any = toBody({ summary: "Quiz 1", start: "2026-09-29T23:59:00-04:00", reminderMinutes: [1440, 60], neoKey: "d2l:ECON371:q1" });
  assert.equal(b.reminders.overrides.length, 2);
  assert.equal(b.extendedProperties.private.neoKey, "d2l:ECON371:q1");
  assert.equal(b.end.dateTime, "2026-09-30T04:59:00.000Z");
});

test("toOut formats start and exposes the key", () => {
  const o = toOut({
    id: "e1",
    summary: "x",
    start: { dateTime: "2026-09-30T03:59:00Z" },
    end: { dateTime: "2026-09-30T04:59:00Z" },
    extendedProperties: { private: { neoKey: "k" } },
  });
  assert.equal(o.neoKey, "k");
  assert.match(o.start, /Sep 29/);
  assert.equal(o.allDay, false);
});
