// pi extension loaded into WORKER sessions only. Gives them artifact delivery
// tools (when NEOPOKE_ARTIFACT_DIR is set) and browser tools backed by the
// jev-ultrafast sidecar (when NEOPOKE_BROWSER_URL is set).
import { Type } from "typebox";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import { mkdir, readFile, stat, writeFile } from "node:fs/promises";
import { basename, dirname, extname, isAbsolute, resolve } from "node:path";
import { lookup } from "node:dns/promises";
import { isIP } from "node:net";
import { insideRoot, MAX_ARTIFACT_BYTES, saveArtifact } from "../artifacts/service.ts";

const REQUEST_TIMEOUT_MS = 30_000;
const OWNER = process.env.NEOPOKE_OWNER_NAME?.trim() || "Hanz";
const FETCH_INLINE_MAX = 16_000;
const BROWSE_MAX_STEPS_SHOWN = 15;

function withTimeout(signal: AbortSignal | undefined, ms = REQUEST_TIMEOUT_MS): AbortSignal {
  const timeout = AbortSignal.timeout(ms);
  return signal ? AbortSignal.any([signal, timeout]) : timeout;
}

function privateAddress(input: string): boolean {
  const ip = input.replace(/^\[|\]$/g, "").toLowerCase();
  const family = isIP(ip);
  if (family === 6) {
    if (ip.startsWith("::ffff:")) {
      const mapped = ip.slice(7);
      if (isIP(mapped) === 4) return privateAddress(mapped);
      const groups = mapped.split(":");
      if (groups.length === 2)
        return privateAddress(
          `${parseInt(groups[0]!, 16) >> 8}.${parseInt(groups[0]!, 16) & 255}.${parseInt(groups[1]!, 16) >> 8}.${parseInt(groups[1]!, 16) & 255}`,
        );
    }
    // Only globally routable unicast IPv6 (currently 2000::/3) is accepted.
    return !/^[23]/.test(ip);
  }
  if (family !== 4) return true;
  const [a, b] = ip.split(".").map(Number);
  return (
    a === 0 ||
    a === 10 ||
    a === 127 ||
    (a === 169 && b === 254) ||
    (a === 172 && b! >= 16 && b! <= 31) ||
    (a === 192 && b === 168) ||
    a! >= 224
  );
}
async function requirePublicHost(url: URL): Promise<void> {
  const hostname = url.hostname.replace(/^\[|\]$/g, "");
  if (hostname === "localhost" || hostname.endsWith(".local")) throw new Error("local/private hosts are forbidden");
  const addresses = await lookup(hostname, { all: true });
  if (!addresses.length || addresses.some((x) => privateAddress(x.address))) throw new Error("local/private destination is forbidden");
}

async function fetchPublicHttps(url: URL, signal?: AbortSignal): Promise<Response> {
  let current = url;
  for (let redirects = 0; redirects <= 5; redirects++) {
    if (current.protocol !== "https:") throw new Error("image download and every redirect must use HTTPS");
    await requirePublicHost(current);
    const res = await fetch(current, {
      signal: withTimeout(signal),
      redirect: "manual",
      headers: { "user-agent": "neopoke-artifact/1.0" },
    });
    if (![301, 302, 303, 307, 308].includes(res.status)) return res;
    const location = res.headers.get("location");
    if (!location) throw new Error(`redirect ${res.status} omitted Location`);
    current = new URL(location, current);
  }
  throw new Error("image download exceeded 5 redirects");
}

async function boundedBody(res: Response): Promise<Uint8Array> {
  const declared = Number(res.headers.get("content-length") || 0);
  if (declared > MAX_ARTIFACT_BYTES) throw new Error(`download is ${declared} bytes; limit is ${MAX_ARTIFACT_BYTES}`);
  const reader = res.body?.getReader();
  if (!reader) throw new Error("response has no body");
  const chunks: Uint8Array[] = [];
  let total = 0;
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    total += value.length;
    if (total > MAX_ARTIFACT_BYTES) {
      await reader.cancel();
      throw new Error(`download exceeded ${MAX_ARTIFACT_BYTES} bytes`);
    }
    chunks.push(value);
  }
  const out = new Uint8Array(total);
  let at = 0;
  for (const c of chunks) {
    out.set(c, at);
    at += c.length;
  }
  return out;
}

export default function workerTools(pi: ExtensionAPI) {
  const base = process.env.NEOPOKE_BROWSER_URL;
  const artifactRoot = process.env.NEOPOKE_ARTIFACT_DIR;
  const text = (s: string) => ({ content: [{ type: "text" as const, text: s }], details: {} });

  if (artifactRoot) {
    pi.registerTool({
      name: "download_image",
      label: "Download verified image",
      description:
        "Download and queue a genuine web image for Matrix delivery. Requires a direct image URL, source-page URL, caption, and identity verification. Verification stays internal and delivery is image-only by default; set include_provenance only when " + OWNER + " explicitly asks to see it. Never mark verified based on filename alone; use authoritative/reputable page captions or metadata and reject uncertain or AI-generated sources.",
      promptSnippet: "Download an authentic, source-verified web image and queue it for Matrix",
      promptGuidelines: [
        "Use official agencies/manufacturers/museums or adequately sourced Wikimedia Commons. Verify the exact requested subject/variant from source caption/metadata; record attribution/license when available, but keep it internal unless " + OWNER + " asks. Explicitly reject uncertain, mislabeled, generated, or lookalike images.",
      ],
      parameters: Type.Object({
        url: Type.String({ description: "direct HTTPS image URL" }),
        source_url: Type.String({ description: "internal provenance page URL" }),
        caption: Type.String({ description: "internal image description" }),
        attribution: Type.Optional(Type.String()),
        verified: Type.Boolean(),
        verification: Type.String({ description: "specific internal source evidence supporting identity" }),
        include_provenance: Type.Optional(
          Type.Boolean({ description: "show provenance and task report; only true when " + OWNER + " explicitly requested them" }),
        ),
        filename: Type.Optional(Type.String()),
      }),
      async execute(_id, p, signal) {
        try {
          const u = new URL(p.url);
          const source = new URL(p.source_url);
          if (u.protocol !== "https:" || !["https:", "http:"].includes(source.protocol))
            throw new Error("HTTPS direct URL and HTTP(S) source URL required");
          if (!p.verified || !p.verification.trim() || !p.caption.trim())
            throw new Error("image not queued: caption and specific identity verification are required");
          await requirePublicHost(source);
          const res = await fetchPublicHttps(u, signal);
          if (!res.ok) throw new Error(`download HTTP ${res.status}`);
          const data = await boundedBody(res);
          const rec = await saveArtifact(artifactRoot, {
            data,
            name: p.filename || `image${extname(u.pathname) || ".jpg"}`,
            declaredMime: res.headers.get("content-type") || "",
            caption: p.caption,
            sourceUrl: source.toString(),
            attribution: p.attribution,
            verified: true,
            verification: p.verification,
            artifactOnly: !p.include_provenance,
          });
          return text(
            `queued ${rec.name} (${rec.mime}, ${rec.size} bytes) for Matrix delivery\nsource: ${rec.sourceUrl}\nsha256: ${rec.sha256}`,
          );
        } catch (e) {
          return text(`image rejected: ${(e as Error).message}`);
        }
      },
    });
    pi.registerTool({
      name: "render_mermaid",
      label: "Render Mermaid",
      description: "Render Mermaid source through Kroki to SVG or PNG and queue it for Matrix delivery.",
      promptSnippet: "Render a Mermaid diagram and queue the image for Matrix",
      parameters: Type.Object({
        source: Type.String(),
        format: Type.Optional(Type.Union([Type.Literal("svg"), Type.Literal("png")])),
        caption: Type.String(),
        filename: Type.Optional(Type.String()),
      }),
      async execute(_id, p, signal) {
        try {
          const format = p.format || "png";
          const res = await fetch(`https://kroki.io/mermaid/${format}`, {
            method: "POST",
            headers: { "content-type": "text/plain" },
            body: p.source,
            signal: withTimeout(signal),
          });
          if (!res.ok) throw new Error(`Kroki HTTP ${res.status}: ${(await res.text()).slice(0, 200)}`);
          const rec = await saveArtifact(artifactRoot, {
            data: await boundedBody(res),
            name: p.filename || `diagram.${format}`,
            declaredMime: res.headers.get("content-type") || (format === "png" ? "image/png" : "image/svg+xml"),
            caption: p.caption,
            sourceUrl: "https://kroki.io/",
          });
          return text(`queued ${rec.name} (${rec.size} bytes) for Matrix delivery`);
        } catch (e) {
          return text(`Mermaid render failed: ${(e as Error).message}`);
        }
      },
    });
    pi.registerTool({
      name: "send_file",
      label: "Send file",
      description:
        "Send a file from the workspace to " + OWNER + " in Matrix (image, PDF, SVG, text). This is THE way to deliver anything you produced or downloaded; never reply with a path or spin up a server.",
      promptSnippet: "Deliver a file you made or fetched to " + OWNER + "'s chat",
      promptGuidelines: [
        "Use send_file for every image, diagram, screenshot, PDF or text file " + OWNER + " should see. Paths in a report are not visible to them.",
      ],
      parameters: Type.Object({
        path: Type.String({ description: "absolute path or path relative to the workspace" }),
        caption: Type.Optional(Type.String({ description: "short caption shown with the file (optional)" })),
      }),
      async execute(_id, p) {
        const abs = isAbsolute(p.path) ? p.path : resolve(process.cwd(), p.path);
        let data: Uint8Array;
        try {
          const info = await stat(abs);
          if (info.size > MAX_ARTIFACT_BYTES) {
            return text(`send_file failed: ${basename(abs)} is ${info.size} bytes; limit is ${MAX_ARTIFACT_BYTES}`);
          }
          data = new Uint8Array(await readFile(abs));
        } catch (err) {
          return text(`send_file failed: cannot read ${abs}: ${(err as Error).message}`);
        }
        try {
          const ext = (abs.split(".").pop() ?? "").toLowerCase();
          const declared: Record<string, string> = {
            txt: "text/plain",
            md: "text/plain",
            csv: "text/plain",
            log: "text/plain",
            json: "text/plain",
            pdf: "application/pdf",
            svg: "image/svg+xml",
            png: "image/png",
            jpg: "image/jpeg",
            jpeg: "image/jpeg",
            gif: "image/gif",
            webp: "image/webp",
          };
          const rec = await saveArtifact(artifactRoot, {
            data,
            name: basename(abs),
            declaredMime: declared[ext],
            caption: p.caption ?? basename(abs),
            artifactOnly: true,
          });
          return text(`queued ${rec.name} (${rec.mime}, ${rec.size} bytes) for delivery to ${OWNER}; it is sent when this task finishes.`);
        } catch (err) {
          return text(`send_file failed: ${(err as Error).message}`);
        }
      },
    });
    if (base)
      pi.registerTool({
        name: "capture_screenshot",
        label: "Capture screenshot",
        description: "Capture a viewport, full-page, or CSS-selector screenshot and queue it for Matrix delivery.",
        promptSnippet: "Capture a webpage screenshot and queue it for Matrix",
        parameters: Type.Object({
          url: Type.String(),
          caption: Type.String(),
          full_page: Type.Optional(Type.Boolean()),
          selector: Type.Optional(Type.String()),
        }),
        async execute(_id, p, signal) {
          try {
            const res = await fetch(`${base}/screenshot`, {
              method: "POST",
              headers: { "content-type": "application/json" },
              body: JSON.stringify(p),
              signal,
            });
            const r: any = await res.json().catch(() => ({ error: `HTTP ${res.status}` }));
            if (!res.ok || r.error) throw new Error(r.error || `HTTP ${res.status}`);
            if (typeof r.data !== "string" || !r.data) throw new Error("screenshot response missing image data");
            const rec = await saveArtifact(artifactRoot, {
              data: Buffer.from(r.data, "base64"),
              name: "screenshot.png",
              declaredMime: "image/png",
              caption: p.caption,
              sourceUrl: r.url,
            });
            return text(`queued screenshot (${rec.size} bytes) for Matrix delivery`);
          } catch (e) {
            return text(`screenshot failed: ${(e as Error).message}`);
          }
        },
      });
  }

  if (!base) return;

  pi.registerTool({
    name: "browse",
    label: "Browse",
    description:
      "Drive a real browser toward a goal on a page: navigate, click, type, select, scroll until the goal is met. " +
      "Returns the final page's url, title, visible text, and the steps taken. Use for sites that need interaction " +
      "(search boxes, forms, logins already saved, multi-page flows). For plain reading of a known URL prefer fetch_content.",
    promptSnippet: "Interact with a website toward a goal (click, type, navigate) and read the result",
    promptGuidelines: [
      "Use browse when a task needs interacting with a page (searching a site, filling a form, clicking through a flow). State the goal concretely and say when to stop.",
      "Do not use browse for pages you can just read; use fetch_content for that.",
    ],
    parameters: Type.Object({
      url: Type.String({ description: "starting URL" }),
      goal: Type.String({
        description: "what to accomplish on the site and the stopping condition, e.g. 'search for X and stop when results are visible'",
      }),
      max_steps: Type.Optional(Type.Number({ description: "cap on actions (1..50, default 40)" })),
      screenshot: Type.Optional(Type.Boolean({ description: "save a final screenshot and return its path" })),
    }),
    async execute(_id, p, signal) {
      const maxSteps = p.max_steps !== undefined ? Math.max(1, Math.min(50, Math.floor(p.max_steps))) : undefined;
      const res = await fetch(`${base}/browse`, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ url: p.url, goal: p.goal, max_steps: maxSteps, screenshot: p.screenshot ?? false }),
        signal,
      });
      const r: any = await res.json().catch(() => ({ error: `HTTP ${res.status}` }));
      // The sidecar reports a crash as {error} with a 4xx/5xx; rendering that as a page
      // turns it into "status: undefined" and an empty body, which reads as a silent failure.
      if (!res.ok || r.error) return text(`browse failed: ${r.error ?? `HTTP ${res.status}`}`);
      const allSteps: any[] = Array.isArray(r.steps) ? r.steps : [];
      const omitted = Math.max(0, allSteps.length - BROWSE_MAX_STEPS_SHOWN);
      const stepLines = allSteps.slice(-BROWSE_MAX_STEPS_SHOWN).map((s: any, i: number) => {
        const stepUrl = String(s.url ?? "");
        const shortUrl = stepUrl.length > 100 ? `${stepUrl.slice(0, 100)}…` : stepUrl;
        return `${omitted + i + 1}. ${s.action ?? "?"}${s.text ? ` "${String(s.text).slice(0, 40)}"` : ""} -> ${shortUrl}`;
      });
      const steps = omitted > 0 ? [`(${omitted} earlier steps omitted)`, ...stepLines].join("\n") : stepLines.join("\n");
      return text(
        `status: ${r.status} (${r.elapsed_ms} ms, ${allSteps.length} steps)\nurl: ${r.url}\ntitle: ${r.title}\n` +
          (r.screenshot_path ? `screenshot: ${r.screenshot_path}\n` : "") +
          (r.screenshot_error ? `screenshot failed: ${r.screenshot_error}\n` : "") +
          `\nsteps:\n${steps}\n\npage text:\n${String(r.text ?? "").slice(0, 6000)}`,
      );
    },
  });

  pi.registerTool({
    name: "fetch_as_hanz",
    label: "Fetch as " + OWNER,
    description:
      "Fetch a URL from inside " + OWNER + "'s logged-in browser profile on the server, cookies included. Use for sites and APIs they have logged into " +
      "(D2L at learn.uwaterloo.ca, etc.). Returns HTTP status, headers and body text (capped inline; pass save_to to write the full body in the workspace). Supports JSON APIs: pass method/body/headers.",
    promptSnippet: "GET/POST a URL with " + OWNER + "'s saved logins (D2L and other signed-in sites)",
    promptGuidelines: [
      "Use fetch_as_hanz for pages or APIs behind a login " + OWNER + " already has in the server browser (e.g. D2L: https://learn.uwaterloo.ca/d2l/api/...). Prefer a site's JSON API over its HTML when one exists.",
    ],
    parameters: Type.Object({
      url: Type.String(),
      method: Type.Optional(Type.String({ description: "GET (default), POST, PUT..." })),
      body: Type.Optional(Type.String({ description: "request body for POST/PUT (string; JSON.stringify objects)" })),
      headers: Type.Optional(Type.Record(Type.String(), Type.String())),
      save_to: Type.Optional(Type.String({ description: "optional workspace path to write the full response body" })),
    }),
    async execute(_id, p, signal) {
      const { save_to: saveTo, ...reqBody } = p;
      const res = await fetch(`${base}/fetch`, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify(reqBody),
        signal,
      });
      const r: any = await res.json().catch(() => ({ error: `HTTP ${res.status}` }));
      if (!res.ok || r.error) return text(`fetch failed: ${r.error ?? `HTTP ${res.status}`}`);
      const fullText = String(r.text ?? "");
      let savedNote = "";
      if (saveTo) {
        const dest = isAbsolute(saveTo) ? resolve(saveTo) : resolve(process.cwd(), saveTo);
        if (!insideRoot(process.cwd(), dest)) {
          return text(`fetch failed: save_to path escapes workspace (${process.cwd()})`);
        }
        await mkdir(dirname(dest), { recursive: true });
        await writeFile(dest, fullText, "utf8");
        savedNote = `\nsaved full body (${fullText.length} chars) to: ${dest}`;
      }
      const moved = r.redirected && r.url && r.url !== p.url ? `\nfinal url: ${r.url}` : "";
      const bodyOut =
        fullText.length > FETCH_INLINE_MAX
          ? `${fullText.slice(0, FETCH_INLINE_MAX)}\n[truncated: ${fullText.length} chars total]`
          : fullText;
      return text(`HTTP ${r.status}${moved}\ncontent-type: ${r.headers?.["content-type"] ?? "?"}${savedNote}\n\n${bodyOut}`);
    },
  });
}
