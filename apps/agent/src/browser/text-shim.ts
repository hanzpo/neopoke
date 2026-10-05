// Minimal OpenAI-compatible /v1/chat/completions server that answers by running a
// toolless pi on the `text_shim` model from models.yaml. Exists so jev-ultrafast's TYPE_TEXT helper has
// a text model without an API key. Loopback only. Set TEXT_MODEL_BASE_URL to it.
import { createServer } from "node:http";
import { spawn } from "node:child_process";
import { modelFor } from "../../../../packages/router/src/models.ts";

const PORT = Number(process.env.NEOPOKE_TEXT_SHIM_PORT ?? 7333);
const MODEL = process.env.NEOPOKE_TEXT_SHIM_MODEL ?? modelFor("text_shim");

function runPi(system: string, user: string, jsonMode: boolean): Promise<string> {
  const sys = jsonMode ? `${system}\n\nRespond with a single JSON object and nothing else.` : system;
  return new Promise((resolve, reject) => {
    const child = spawn("pi", ["-p", "--no-tools", "--no-extensions", "--no-session", "--model", MODEL, "--system-prompt", sys, user], {
      stdio: ["ignore", "pipe", "pipe"],
      env: process.env,
    });
    let out = "";
    let err = "";
    child.stdout.on("data", (d) => (out += d.toString()));
    child.stderr.on("data", (d) => (err += d.toString()));
    const timer = setTimeout(() => child.kill("SIGTERM"), 60_000);
    child.on("close", (code) => {
      clearTimeout(timer);
      if (code !== 0 && !out.trim()) return reject(new Error(err.trim().slice(0, 300) || `pi exited ${code}`));
      let text = out.trim();
      if (jsonMode) {
        const a = text.indexOf("{");
        const b = text.lastIndexOf("}");
        if (a >= 0 && b > a) text = text.slice(a, b + 1);
      }
      resolve(text);
    });
    child.on("error", reject);
  });
}

const server = createServer(async (req, res) => {
  if (req.method === "GET" && req.url === "/health") {
    res.writeHead(200, { "content-type": "application/json" });
    return res.end(JSON.stringify({ ok: true, model: MODEL }));
  }
  if (req.method !== "POST" || !req.url?.endsWith("/chat/completions")) {
    res.writeHead(404);
    return res.end();
  }
  const chunks: Buffer[] = [];
  for await (const c of req) chunks.push(c as Buffer);
  try {
    const body = JSON.parse(Buffer.concat(chunks).toString("utf8"));
    const msgs: { role: string; content: string }[] = body.messages ?? [];
    const system = msgs
      .filter((m) => m.role === "system")
      .map((m) => m.content)
      .join("\n");
    const user = msgs
      .filter((m) => m.role !== "system")
      .map((m) => m.content)
      .join("\n");
    const jsonMode = body.response_format?.type === "json_object";
    const content = await runPi(system, user, jsonMode);
    res.writeHead(200, { "content-type": "application/json" });
    res.end(
      JSON.stringify({
        id: `shim-${Date.now()}`,
        object: "chat.completion",
        model: body.model ?? MODEL,
        choices: [{ index: 0, message: { role: "assistant", content }, finish_reason: "stop" }],
        usage: { prompt_tokens: 0, completion_tokens: 0, total_tokens: 0 },
      }),
    );
  } catch (err) {
    res.writeHead(500, { "content-type": "application/json" });
    res.end(JSON.stringify({ error: { message: (err as Error).message } }));
  }
});

server.listen(PORT, "127.0.0.1", () => console.log(`[text-shim] ${MODEL} on http://127.0.0.1:${PORT}/v1/chat/completions`));
