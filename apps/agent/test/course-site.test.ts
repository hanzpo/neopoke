import { test } from "node:test";
import assert from "node:assert/strict";
import { parseDueDate, parseCourseTables, slug } from "../src/recipes/course-site.ts";

const now = new Date("2026-09-21T12:00:00Z");

test("parseDueDate handles course-page formats in Toronto time", () => {
  assert.equal(parseDueDate("Tuesday, September 22, 2026 at 5pm", now), "2026-09-22T21:00:00.000Z");
  assert.equal(parseDueDate("Sep 22, 2026 11:59 PM", now), "2026-09-23T03:59:00.000Z");
  assert.equal(parseDueDate("2026-12-01 17:00", now), "2026-12-01T22:00:00.000Z");
  assert.equal(parseDueDate("Oct 6", now), "2026-10-07T03:59:00.000Z"); // year inferred, end of day
  assert.equal(parseDueDate("Friday, January 8 at 5pm", now), "2027-01-08T22:00:00.000Z"); // rolls to next year, EST
  assert.equal(parseDueDate("TBA", now), null);
  assert.equal(parseDueDate("When announced on piazza", now), null);
});

test("parseCourseTables reads the CS 240 assignments table shape (unclosed td/tr)", () => {
  const html = `
  <table><thead><tr><th>Assignment</th><th>Release date (Tentative)</th><th>Due date and time</th><th>Files</th></tr></thead>
  <tbody>
  <tr><td>Assignment 1</td><td>Tuesday, September 10, 2026</td><td>Tuesday, September 22, 2026 at 5pm</td><td><a href="A1.pdf">A1.pdf</a> <!-- hidden -->
  <tr><td>Midterm Exam (In-person)</td><td>Thursday, October 22, 2026 at 4:30pm</td><td>Thursday, October 22, 2026 at 6:20pm</td><td></td>
  <tr><td>Final Exam</td><td>TBA</td><td>TBA</td><td></td>
  </table>
  <table><tr><th>What</th><th>When</th></tr><tr><td>Announcements</td><td>Daily</td></tr></table>`;
  const items = parseCourseTables(html, now);
  assert.deepEqual(items, [
    { title: "Assignment 1", due: "2026-09-22T21:00:00.000Z" },
    { title: "Midterm Exam (In-person)", due: "2026-10-22T20:30:00.000Z" }, // exam start, not end
  ]);
});

test("slug is stable", () => {
  assert.equal(slug("Programming Question 1 (PQ1)"), "programming-question-1-pq1");
});
