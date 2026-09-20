// pi extension loaded into WORKER sessions only. Gives them a `browse` tool
// backed by the jev-ultrafast sidecar (Jev picks each click/type; a text
// model only writes what to type). Activated by NEOPOKE_BROWSER_URL.
import { Type } from "typebox";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";

export default function workerTools(pi: ExtensionAPI) {
  const base = process.env.NEOPOKE_BROWSER_URL;
  if (!base) return;
  const text = (s: string) => ({ content: [{ type: "text" as const, text: s }], details: {} });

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
      goal: Type.String({ description: "what to accomplish on the site and the stopping condition, e.g. 'search for X and stop when results are visible'" }),
      max_steps: Type.Optional(Type.Number({ description: "cap on actions (default 40)" })),
      screenshot: Type.Optional(Type.Boolean({ description: "save a final screenshot and return its path" })),
    }),
    async execute(_id, p, signal) {
      const res = await fetch(`${base}/browse`, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ url: p.url, goal: p.goal, max_steps: p.max_steps, screenshot: p.screenshot ?? false }),
        signal,
      });
      const r: any = await res.json().catch(() => ({ status: "error", error: `HTTP ${res.status}` }));
      if (r.status === "error") return text(`browse failed: ${r.error}`);
      const steps = (r.steps ?? []).map((s: any, i: number) => `${i + 1}. ${s.action ?? "?"}${s.text ? ` "${String(s.text).slice(0, 40)}"` : ""} -> ${s.url}`).join("\n");
      return text(
        `status: ${r.status} (${r.elapsed_ms} ms, ${(r.steps ?? []).length} steps)\nurl: ${r.url}\ntitle: ${r.title}\n` +
          (r.screenshot_path ? `screenshot: ${r.screenshot_path}\n` : "") +
          `\nsteps:\n${steps}\n\npage text:\n${String(r.text ?? "").slice(0, 6000)}`,
      );
    },
  });

  pi.registerTool({
    name: "fetch_as_hanz",
    label: "Fetch as Hanz",
    description:
      "Fetch a URL from inside Hanz's logged-in browser profile on the server, cookies included. Use for sites and APIs he has logged into " +
      "(D2L at learn.uwaterloo.ca, etc.). Returns HTTP status, headers and body text. Supports JSON APIs: pass method/body/headers.",
    promptSnippet: "GET/POST a URL with Hanz's saved logins (D2L and other signed-in sites)",
    promptGuidelines: [
      "Use fetch_as_hanz for pages or APIs behind a login Hanz already has in the server browser (e.g. D2L: https://learn.uwaterloo.ca/d2l/api/...). Prefer a site's JSON API over its HTML when one exists.",
    ],
    parameters: Type.Object({
      url: Type.String(),
      method: Type.Optional(Type.String({ description: "GET (default), POST, PUT..." })),
      body: Type.Optional(Type.String({ description: "request body for POST/PUT (string; JSON.stringify objects)" })),
      headers: Type.Optional(Type.Record(Type.String(), Type.String())),
    }),
    async execute(_id, p, signal) {
      const res = await fetch(`${base}/fetch`, { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(p), signal });
      const r: any = await res.json().catch(() => ({ error: `HTTP ${res.status}` }));
      if (r.error) return text(`fetch failed: ${r.error}`);
      return text(`HTTP ${r.status}\ncontent-type: ${r.headers?.["content-type"] ?? "?"}\n\n${String(r.text ?? "").slice(0, 60_000)}`);
    },
  });
}
