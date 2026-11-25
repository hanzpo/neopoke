import { createHash, randomUUID } from "node:crypto";
import { mkdir, writeFile } from "node:fs/promises";
import { basename, resolve, sep } from "node:path";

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
  const normalized = declared.split(";")[0]?.trim().toLowerCase();
  if (normalized === "text/plain") return "text/plain";
}

function decodeXmlEntities(s: string): string {
  return s
    .replace(/&#x([0-9a-f]+);?/gi, (_, hex) => {
      const cp = parseInt(hex, 16);
      return cp >= 0 && cp <= 0x10ffff ? String.fromCodePoint(cp) : "";
    })
    .replace(/&#(\d+);?/g, (_, dec) => {
      const cp = parseInt(dec, 10);
      return cp >= 0 && cp <= 0x10ffff ? String.fromCodePoint(cp) : "";
    })
    .replace(/&colon;/gi, ":")
    .replace(/&tab;/gi, "\t")
    .replace(/&newline;/gi, "\n");
}

function safeSvg(data: Uint8Array): boolean {
  const svg = Buffer.from(data).toString("utf8");
  if (/<(?:script|foreignobject|animate|animatemotion|animatetransform|set|use)\b/i.test(svg)) return false;
  if (/\son[a-z]+\s*=/i.test(svg)) return false;
  if (/\burl\s*\(/i.test(svg)) return false;
  if (/(?:href|src)\s*=\s*["']\s*(?:https?:|data:|javascript:)/i.test(svg)) return false;
  const decoded = decodeXmlEntities(svg).replace(/[\u0000-\u0020]+/g, "");
  if (/javascript:/i.test(decoded)) return false;
  return true;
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
