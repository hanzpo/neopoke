import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { parseModels, repoModelsPath, ROLES } from "../src/models.ts";

const base = `
roles:
  gatekeeper: go/a
  ephemeral: go/b
  extract: go/c
  text_shim: go/d
  title: go/e
fallbacks:
  gatekeeper: go/z
`;

test("the repo models.yaml names a model for every role", () => {
  const m = parseModels(readFileSync(repoModelsPath(), "utf8"));
  for (const r of ROLES) assert.match(m.roles[r], /^[^/]+\/.+$/);
});

test("a per-machine override replaces only the keys it sets", () => {
  const m = parseModels(base, { text: "roles:\n  ephemeral: go/x\n", source: "user" });
  assert.equal(m.roles.ephemeral, "go/x");
  assert.equal(m.roles.gatekeeper, "go/a");
  assert.equal(m.fallbacks.gatekeeper, "go/z");
});

test("rejects unknown roles, bad ids and missing roles", () => {
  assert.throws(() => parseModels(base + "\n  bogus: go/q\n"), /unknown role/);
  assert.throws(() => parseModels("roles:\n  gatekeeper: nope\n"), /provider\/model/);
  assert.throws(() => parseModels("roles:\n  gatekeeper: go/a\n"), /no model for role "ephemeral"/);
});
