import assert from "node:assert/strict";
import test from "node:test";
import { parseSites } from "../src/sites/login.ts";

test("site login targets can share another target's credentials", () => {
  const [schedule, learn] = parseSites([
    "uwaterloo|uwaterloo.ca|https://uwaterloo.ca/final-examination-schedule/saml_login|https://uwaterloo.ca",
    "uwaterloo-learn|learn.uwaterloo.ca|https://learn.uwaterloo.ca/login|https://learn.uwaterloo.ca|uwaterloo",
  ]);

  assert.equal(schedule.credentialsSite, "uwaterloo");
  assert.equal(learn.credentialsSite, "uwaterloo");
  assert.deepEqual(learn.hosts, ["learn.uwaterloo.ca"]);
});

test("malformed site login targets are ignored", () => {
  assert.deepEqual(parseSites(["missing|fields", "x|x.test|not-a-url|https://x.test"]), []);
});
