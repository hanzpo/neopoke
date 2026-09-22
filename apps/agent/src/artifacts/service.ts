import { createHash, randomUUID } from "node:crypto";
import { constants } from "node:fs";
import { mkdir, open, readdir, rm, writeFile } from "node:fs/promises";
import { basename, dirname, resolve, sep } from "node:path";

export const MAX_ARTIFACT_BYTES = 20 * 1024 * 1024;
export const ALLOWED_MIME = new Set([
  "image/png",
  "image/jpeg",
  "image/gif",
  "image/webp",
  "image/svg+xml",
  "application/pdf",
  "text/plain",
]);

export interface ArtifactRecord {
  path: string;
  name: string;
  mime: string;
  caption: string;
  sourceUrl?: string;
  attribution?: string;
  verified?: boolean;
  verification?: string;
  /** Suppress task commentary and visible metadata; verification remains in this internal manifest. */
  artifactOnly?: boolean;
  sha256: string;
  size: number;
}

export interface LoadedArtifact extends ArtifactRecord {
  data: Uint8Array;
}

export function insideRoot(root: string, candidate: string): boolean {
  const r = resolve(root);
  const c = resolve(candidate);
  return c === r || c.startsWith(r + sep);
}

export function sniffMime(data: Uint8Array, declared = ""): string | undefined {
  if (data.length >= 8 && Buffer.from(data.subarray(0, 8)).equals(Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]))) return "image/png";
  if (data[0] === 0xff && data[1] === 0xd8 && data[2] === 0xff) return "image/jpeg";
  const head = Buffer.from(data.subarray(0, 64)).toString("utf8").trimStart().toLowerCase();
  if (head.startsWith("gif87a") || head.startsWith("gif89a")) return "image/gif";
  if (head.startsWith("riff") && Buffer.from(data.subarray(8, 12)).toString() === "WEBP") return "image/webp";
  if (
    head.startsWith("<svg") ||
    (head.startsWith("<?xml") && Buffer.from(data.subarray(0, 1024)).toString("utf8").toLowerCase().includes("<svg"))
  )
    return "image/svg+xml";
  if (head.startsWith("%pdf-")) return "application/pdf";
  if (declared.split(";")[0] === "text/plain") return "text/plain";
}

function safeSvg(data: Uint8Array): boolean {
  const svg = Buffer.from(data).toString("utf8");
  return !/<script\b|<foreignobject\b|\son[a-z]+\s*=|(?:href|src)\s*=\s*["']\s*(?:https?:|data:|javascript:)/i.test(svg);
}

export async function saveArtifact(
  root: string,
  input: {
    data: Uint8Array;
    name: string;
    declaredMime?: string;
    caption: string;
    sourceUrl?: string;
    attribution?: string;
    verified?: boolean;
    verification?: string;
    artifactOnly?: boolean;
  },
): Promise<ArtifactRecord> {
  if (!input.data.length) throw new Error("artifact is empty");
  if (input.data.length > MAX_ARTIFACT_BYTES) throw new Error(`artifact exceeds ${MAX_ARTIFACT_BYTES} byte limit`);
  const mime = sniffMime(input.data, input.declaredMime);
  if (!mime || !ALLOWED_MIME.has(mime)) throw new Error(`unsupported or mismatched artifact type (${input.declaredMime || "unknown"})`);
  if (mime === "image/svg+xml" && !safeSvg(input.data)) throw new Error("unsafe active or externally-referencing SVG rejected");
  await mkdir(root, { recursive: true, mode: 0o2770 });
  const safeBase =
    basename(input.name)
      .replace(/[^a-zA-Z0-9._-]/g, "_")
      .slice(0, 100) || "artifact";
  const path = resolve(root, `${randomUUID()}-${safeBase}`);
  if (!insideRoot(root, path)) throw new Error("artifact path escaped allowlisted root");
  await writeFile(path, input.data, { mode: 0o640, flag: "wx" });
  const record: ArtifactRecord = {
    path,
    name: safeBase,
    mime,
    caption: input.caption.slice(0, 1000),
    sourceUrl: input.sourceUrl,
    attribution: input.attribution,
    verified: input.verified,
    verification: input.verification?.slice(0, 1000),
    artifactOnly: input.artifactOnly,
    sha256: createHash("sha256").update(input.data).digest("hex"),
    size: input.data.length,
  };
  await writeFile(path + ".json", JSON.stringify(record), { mode: 0o640, flag: "wx" });
  return record;
}

export async function loadArtifacts(root: string): Promise<LoadedArtifact[]> {
  let names: string[];
  try {
    names = await readdir(root);
  } catch {
    return [];
  }
  const out: LoadedArtifact[] = [];
  for (const name of names) {
    if (!name.endsWith(".json")) continue;
    let manifest;
    let artifact;
    try {
      // O_NOFOLLOW prevents a worker-controlled symlink from making the daemon
      // read a file outside the per-task artifact directory.
      manifest = await open(resolve(root, name), constants.O_RDONLY | constants.O_NOFOLLOW);
      const record = JSON.parse(await manifest.readFile({ encoding: "utf8" })) as ArtifactRecord;
      if (
        !record ||
        typeof record.path !== "string" ||
        typeof record.name !== "string" ||
        typeof record.mime !== "string" ||
        typeof record.caption !== "string" ||
        typeof record.sha256 !== "string" ||
        typeof record.size !== "number"
      )
        continue;
      if (!insideRoot(root, record.path) || resolve(record.path + ".json") !== resolve(root, name)) continue;
      if (record.size <= 0 || record.size > MAX_ARTIFACT_BYTES || !ALLOWED_MIME.has(record.mime)) continue;
      artifact = await open(record.path, constants.O_RDONLY | constants.O_NOFOLLOW);
      const s = await artifact.stat();
      if (!s.isFile() || s.size !== record.size) continue;
      // Read through the validated descriptor and return those exact bytes. This
      // closes both checksum-tampering and validate-then-swap races.
      const data = await artifact.readFile();
      if (createHash("sha256").update(data).digest("hex") !== record.sha256) continue;
      if (sniffMime(data, record.mime) !== record.mime) continue;
      if (record.mime === "image/svg+xml" && !safeSvg(data)) continue;
      out.push({ ...record, data });
    } catch {
      /* malformed manifests and symlinks are ignored */
    } finally {
      await artifact?.close().catch(() => {});
      await manifest?.close().catch(() => {});
    }
  }
  return out;
}

export async function cleanupArtifacts(root: string): Promise<void> {
  const r = resolve(root);
  if (basename(dirname(r)) !== ".artifacts" || !/^task-\d+$/.test(basename(r)))
    throw new Error("refusing to clean non-task artifact directory");
  await rm(r, { recursive: true, force: true });
}
