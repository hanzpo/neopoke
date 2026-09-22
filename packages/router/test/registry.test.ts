import { test } from "node:test";
import assert from "node:assert/strict";
import { parseRegistry, activeProviders } from "../src/registry.ts";

const yaml = `
default: a
providers:
  - { id: a, kind: pi, model: x/y, criteria: A, hosts: [laptop, ec2] }
  - { id: b, kind: subprocess, command: [claude, -p], criteria: B, hosts: [laptop] }
  - { id: c, kind: pi, model: x/z, criteria: C, enabled: false }
`;

test("parses and filters by host", () => {
  const reg = parseRegistry(yaml, "t", "ec2");
  assert.equal(reg.default, "a");
  assert.deepEqual(
    activeProviders(reg).map((p) => p.id),
    ["a"],
  );
  const lap = parseRegistry(yaml, "t", "laptop");
  assert.deepEqual(
    activeProviders(lap).map((p) => p.id),
    ["a", "b"],
  );
  assert.deepEqual(
    activeProviders(lap, new Set(["a"])).map((p) => p.id),
    ["b"],
  );
});

test("rejects bad entries", () => {
  assert.throws(() => parseRegistry("providers: []", "t"), /non-empty/);
  assert.throws(() => parseRegistry("providers: [{id: a, kind: pi, model: nope, criteria: x}]", "t"), /provider\/model/);
  assert.throws(() => parseRegistry("default: zz\nproviders: [{id: a, kind: pi, model: x/y, criteria: x}]", "t"), /default/);
  assert.throws(
    () => parseRegistry("providers: [{id: a, kind: pi, model: x/y, criteria: x}, {id: a, kind: pi, model: x/y, criteria: x}]", "t"),
    /duplicate/,
  );
});
