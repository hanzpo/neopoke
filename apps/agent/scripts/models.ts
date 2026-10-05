// `pnpm models`: what OpenCode Go offers right now, what changed since the last run,
// which of those pi does not know yet, and whether every role in models.yaml still
// points at something sensible. `--sync` adds the models pi is missing to pi's
// models.json so a new release is usable the same day (pi's built-in catalog lags).
//
//   pnpm models            report
//   pnpm models --sync     report, then write missing models into pi's models.json
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, join } from "node:path";
import { loadModels, ROLES } from "../../../packages/router/src/models.ts";

// pi-ai does not export its catalog; it sits next to the entry point.
const { MODELS } = (await import(new URL("models.generated.js", import.meta.resolve("@earendil-works/pi-ai")).href)) as {
  MODELS: Record<string, Record<string, any>>;
};

const GO = "opencode-go";
const GO_BASE = "https://opencode.ai/zen/go/v1";
const NEOPOKE_HOME = process.env.NEOPOKE_HOME ?? join(homedir(), ".neopoke");
const SEEN_FILE = join(NEOPOKE_HOME, "models-seen.json");
const PI_MODELS = join(process.env.PI_CODING_AGENT_DIR ?? join(homedir(), ".pi", "agent"), "models.json");

/** Ids that must never fill a role: trains on prompts, may vanish, or broken tool calls. */
export function avoidReason(id: string): string | null {
  if (/-contributor$/.test(id)) return "trains on your prompts";
  if (/-free$|-preview|-exp$|-alpha$/.test(id)) return "free/preview: may vanish";
  if (id === "gpt-5.6-luna" || id === "qwen3.8-flash") return "broken tool calls reported";
  return null;
}

function goKey(): string {
  if (process.env.OPENCODE_API_KEY) return process.env.OPENCODE_API_KEY;
  try {
    const k = execFileSync("pi", ["auth", "print-api-key", "--provider", GO], {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
    }).trim();
    if (k) return k;
  } catch {}
  const oc = join(homedir(), ".local", "share", "opencode", "auth.json");
  if (existsSync(oc)) {
    const k = JSON.parse(readFileSync(oc, "utf8"))[GO]?.key;
    if (k) return k;
  }
  throw new Error("no OpenCode Go key: set OPENCODE_API_KEY or add opencode-go to pi's auth.json");
}

async function goModels(): Promise<string[]> {
  const res = await fetch(`${GO_BASE}/models`, { headers: { authorization: `Bearer ${goKey()}` } });
  if (!res.ok) throw new Error(`GET ${GO_BASE}/models: ${res.status}`);
  const body = (await res.json()) as { data?: { id: string }[] };
  return (body.data ?? []).map((m) => m.id).sort();
}

/** Models pi can select right now (built-in catalog plus models.json), from `pi --list-models`. */
function piModels(): Set<string> {
  // pi hides models it has no auth for, so hand it the key we already found.
  const env = { ...process.env, OPENCODE_API_KEY: goKey() };
  const out = execFileSync("pi", ["--list-models"], { encoding: "utf8", stdio: ["ignore", "pipe", "ignore"], env });
  return new Set(
    out
      .split("\n")
      .map((l) => l.trim().split(/\s+/))
      .filter((c) => c[0] === GO && c[1])
      .map((c) => c[1]!),
  );
}

/** A models.json entry for a model pi lacks, copying api and compat from its closest built-in sibling. */
export function entryFor(id: string): Record<string, unknown> {
  const builtIn = Object.values(MODELS[GO] ?? {});
  const family = id.split("-")[0];
  const sib = builtIn.find((m) => m.id.split("-")[0] === family) ?? builtIn.find((m) => m.api === "openai-completions");
  return {
    id,
    name: `${id} (synced)`,
    api: sib?.api ?? "openai-completions",
    baseUrl: sib?.baseUrl ?? GO_BASE,
    reasoning: sib?.reasoning ?? true,
    input: ["text"],
    ...(sib?.compat ? { compat: sib.compat } : {}),
    contextWindow: 128_000,
    maxTokens: 32_000,
  };
}

function sync(missing: string[]) {
  const cfg = existsSync(PI_MODELS) ? JSON.parse(readFileSync(PI_MODELS, "utf8")) : {};
  cfg.providers ??= {};
  const prov = (cfg.providers[GO] ??= {});
  prov.models ??= [];
  for (const id of missing) {
    const i = prov.models.findIndex((m: { id: string }) => m.id === id);
    if (i >= 0) prov.models[i] = entryFor(id);
    else prov.models.push(entryFor(id));
  }
  mkdirSync(dirname(PI_MODELS), { recursive: true });
  writeFileSync(PI_MODELS, JSON.stringify(cfg, null, 2) + "\n");
  console.log(`\nwrote ${missing.length} model(s) to ${PI_MODELS}`);
}

const ids = await goModels();
const seen: string[] = existsSync(SEEN_FILE) ? JSON.parse(readFileSync(SEEN_FILE, "utf8")) : [];
const added = seen.length ? ids.filter((i) => !seen.includes(i)) : [];
const removed = seen.filter((i) => !ids.includes(i));
const known = piModels();
const missing = ids.filter((i) => !known.has(i));

console.log(`OpenCode Go offers ${ids.length} models${seen.length ? "" : " (first run: nothing to diff against)"}`);
for (const id of ids) {
  const flags = [added.includes(id) ? "NEW" : "", known.has(id) ? "" : "not in pi", avoidReason(id) ?? ""].filter(Boolean);
  console.log(`  ${id.padEnd(32)} ${flags.join(", ")}`);
}
if (removed.length) console.log(`\nGone since last run: ${removed.join(", ")}`);

const models = loadModels();
console.log(`\nRoles (${models.sources.join(" + ")}):`);
let problems = 0;
for (const r of ROLES) {
  for (const [kind, m] of [
    ["", models.roles[r]],
    [" fallback", models.fallbacks[r]],
  ] as const) {
    if (!m) continue;
    const [prov, id] = [m.split("/")[0]!, m.slice(m.indexOf("/") + 1)];
    const issue =
      prov !== GO
        ? null
        : !ids.includes(id)
          ? "NOT OFFERED by Go any more"
          : !known.has(id) && !process.argv.includes("--sync")
            ? "pi does not know it: run with --sync"
            : avoidReason(id);
    if (issue) problems++;
    console.log(`  ${(r + kind).padEnd(20)} ${m}${issue ? `  <- ${issue}` : ""}`);
  }
}

mkdirSync(NEOPOKE_HOME, { recursive: true });
writeFileSync(SEEN_FILE, JSON.stringify(ids, null, 2) + "\n");
if (process.argv.includes("--sync") && missing.length) sync(missing);
if (problems) process.exitCode = 1;
