import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { parseRegistry, activeProviders } from "../src/registry.ts";
import { modelFor } from "../src/models.ts";

const yaml = `
default: a
providers:
  - { id: a, kind: pi, model: x/y, criteria: A, hosts: [laptop, ec2] }
  - { id: b, kind: pi, model: x/b, criteria: B, hosts: [laptop] }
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
  assert.throws(() => parseRegistry("providers: [{id: a, kind: subprocess, command: [claude], criteria: x}]", "t"), /only kind "pi"/);
  assert.throws(
    () => parseRegistry("providers: [{id: a, kind: pi, model: x/y, criteria: x}, {id: a, kind: pi, model: x/y, criteria: x}]", "t"),
    /duplicate/,
  );
});

test("resolves @role models through models.yaml", () => {
  const reg = parseRegistry('providers: [{id: g, kind: pi, model: "@gatekeeper", criteria: x}]', "t", "ec2", (r) => `go/${r}-model`);
  assert.equal((reg.providers[0] as { model: string }).model, "go/gatekeeper-model");
  assert.throws(
    () => parseRegistry('providers: [{id: g, kind: pi, model: "@nope", criteria: x}]', "t", "ec2", () => "a/b"),
    /unknown role/,
  );
});

test("the repo providers.yaml resolves against the repo models.yaml", () => {
  const path = join(dirname(fileURLToPath(import.meta.url)), "..", "providers.yaml");
  const reg = parseRegistry(readFileSync(path, "utf8"), path, "ec2", modelFor);
  const gk = reg.providers.find((p) => p.id === reg.default) as { model: string };
  assert.equal(gk.model, modelFor("gatekeeper"));
});
