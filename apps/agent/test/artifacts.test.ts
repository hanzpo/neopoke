import test from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, readFile, rename, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { cleanupArtifacts, insideRoot, loadArtifacts, saveArtifact, sniffMime } from "../src/artifacts/service.ts";

const PNG = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 0]);

test("sniffs types instead of trusting content-type", () => {
  assert.equal(sniffMime(PNG, "text/plain"), "image/png");
  assert.equal(sniffMime(Buffer.from("not an image"), "image/jpeg"), undefined);
});

test("stores, validates and cleans a task artifact", async () => {
  const parent = await mkdtemp(join(tmpdir(), "neo-artifacts-"));
  const root = join(parent, ".artifacts", "task-42");
  const saved = await saveArtifact(root, {
    data: PNG,
    name: "../shot.png",
    declaredMime: "image/png",
    caption: "A screenshot",
    sourceUrl: "https://example.test/source",
    verification: "Official caption identifies it",
    verified: true,
    artifactOnly: true,
  });
  assert.equal(saved.name, "shot.png");
  assert.ok(insideRoot(root, saved.path));
  const loaded = await loadArtifacts(root);
  assert.deepEqual(
    loaded.map((x) => x.name),
    ["shot.png"],
  );
  assert.deepEqual(Buffer.from(loaded[0]!.data), PNG);
  assert.equal(loaded[0]!.artifactOnly, true, "image-only delivery preference survives the manifest round trip");
  assert.equal(loaded[0]!.verification, "Official caption identifies it", "verification is retained internally");
  await writeFile(saved.path, Buffer.from([137, 80, 78, 71, 13, 10, 26, 10, 1, 1, 1, 1]));
  assert.equal((await loadArtifacts(root)).length, 0, "same-size checksum tampering is rejected");

  const outside = join(parent, "outside.png");
  await writeFile(outside, PNG);
  await rename(saved.path, saved.path + ".old");
  await symlink(outside, saved.path);
  assert.equal((await loadArtifacts(root)).length, 0, "artifact symlinks are rejected");
  await cleanupArtifacts(root);
  await assert.rejects(readFile(saved.path));
});

test("rejects unsupported bytes and unsafe cleanup roots", async () => {
  const root = await mkdtemp(join(tmpdir(), "neo-reject-"));
  await assert.rejects(
    saveArtifact(root, { data: Buffer.from("secret"), name: "x.jpg", declaredMime: "image/jpeg", caption: "x" }),
    /unsupported/,
  );
  await assert.rejects(
    saveArtifact(root, {
      data: Buffer.from('<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>'),
      name: "x.svg",
      declaredMime: "image/svg+xml",
      caption: "x",
    }),
    /unsafe/,
  );
  await assert.rejects(cleanupArtifacts(root), /refusing/);
});
