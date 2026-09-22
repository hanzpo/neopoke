import { test } from "node:test";
import assert from "node:assert/strict";
import { parseDueDate, parseCourseTables, parseDueLines, parseCoursePage, slug } from "../src/recipes/course-site.ts";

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

test("struck-out old dates are ignored (CS 251 style) and em-dash separators parse", () => {
  const html = `<table><tr><th>Assignment</th><th>Due Date</th></tr>
  <tr><td><a href="a1.pdf">Assignment 1</a></td><td>Wednesday September 30 &mdash; 10:00 pm</td></tr>
  <tr><td>Assignment 2</td><td><s>Wednesday October 8th</s> Friday October 10th &mdash; 10:00 pm</td></tr>
  <tr><td>ARM Reading</td><td></td></tr></table>`;
  assert.deepEqual(parseCourseTables(html, now), [
    { title: "Assignment 1", due: "2026-10-01T02:00:00.000Z" },
    { title: "Assignment 2", due: "2026-10-11T02:00:00.000Z" },
  ]);
});

test("list items with '(due DATE at TIME)' parse (CS 241 style), comments ignored", () => {
  const html = `<ul>
  <!--<li>No assignments are currently available.</li>-->
  <!--<li><a href="$(x)">Assignment n</a> (due $(date) at $(time))</li>-->
  <li><a href="/~cs241/a1/">Assignment 1</a> (due September 25th at 5:00pm)</li>
  <li><!--<a href="/~cs241/a3/">-->Assignment 3<!--</a>--> (due October 9th at 5:00pm)</li>
  <li>Read the outline.</li></ul>`;
  assert.deepEqual(parseDueLines(html, now), [
    { title: "Assignment 1", due: "2026-09-25T21:00:00.000Z" },
    { title: "Assignment 3", due: "2026-10-09T21:00:00.000Z" },
  ]);
  assert.equal(parseCoursePage(html, now).length, 2);
});
