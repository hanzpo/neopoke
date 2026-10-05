import { readFileSync, existsSync } from "node:fs";
import { homedir, hostname } from "node:os";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import YAML from "yaml";
import { ROLES, modelFor, type Role } from "./models.ts";

export type Host = string;
export type Complexity = "trivial" | "moderate" | "hard";
export type ThinkingLevel = "off" | "minimal" | "low" | "medium" | "high" | "xhigh" | "max";

/** Jev option rubric. A plain string works; the object form sharpens boundaries (see docs.typesafe.ai/primitives/advanced). */
export type Criteria = string | { what: string; not_for?: string; examples?: string[] };

interface ProviderBase {
  id: string;
  criteria: Criteria;
  hosts?: Host[];
  enabled?: boolean;
  thinking?: Partial<Record<Complexity, ThinkingLevel>>;
}
export interface PiProvider extends ProviderBase {
  kind: "pi";
  /** "provider/model" as in `pi --list-models`, or "@role" for the model models.yaml gives that role */
  model: string;
}
export interface SubprocessProvider extends ProviderBase {
  kind: "subprocess";
  command: string[];
  /** args to append when resuming a harness session; session id is appended after */
  resume?: string[];
}
export type ProviderEntry = PiProvider | SubprocessProvider;

export interface Registry {
  default: string;
  providers: ProviderEntry[];
  source: string;
  host: Host;
}

export function detectHost(): Host {
  if (process.env.NEOPOKE_HOST) return process.env.NEOPOKE_HOST;
  const h = hostname();
  return /^ip-\d+-\d+-\d+-\d+/.test(h) || h === "neopoke" ? "ec2" : "laptop";
}

export function registryPath(): string {
  if (process.env.NEOPOKE_PROVIDERS) return process.env.NEOPOKE_PROVIDERS;
  const user = join(process.env.NEOPOKE_HOME ?? join(homedir(), ".neopoke"), "providers.yaml");
  if (existsSync(user)) return user;
  return join(dirname(fileURLToPath(import.meta.url)), "..", "providers.yaml");
}

export function parseRegistry(
  text: string,
  source: string,
  host: Host = detectHost(),
  roleModel: (role: Role) => string = (r) => {
    throw new Error(`no models.yaml to resolve @${r}`);
  },
): Registry {
  const raw = YAML.parse(text) as { default?: string; providers?: ProviderEntry[] };
  if (!raw || !Array.isArray(raw.providers) || raw.providers.length === 0) {
    throw new Error(`${source}: "providers" must be a non-empty list`);
  }
  const seen = new Set<string>();
  for (const p of raw.providers) {
    if (!p.id || !p.kind || !p.criteria) throw new Error(`${source}: provider needs id, kind, criteria: ${JSON.stringify(p)}`);
    if (seen.has(p.id)) throw new Error(`${source}: duplicate provider id ${p.id}`);
    seen.add(p.id);
    if (p.kind === "pi" && p.model?.startsWith("@")) {
      const role = p.model.slice(1);
      if (!(ROLES as readonly string[]).includes(role)) throw new Error(`${source}: ${p.id}: unknown role ${p.model}`);
      p.model = roleModel(role as Role);
    }
    if (p.kind === "pi" && !/^[^/]+\/.+$/.test(p.model ?? ""))
      throw new Error(`${source}: ${p.id}: model must be "provider/model" or "@role"`);
    if (p.kind === "subprocess" && (!Array.isArray(p.command) || p.command.length === 0))
      throw new Error(`${source}: ${p.id}: command must be a non-empty list`);
  }
  const def = raw.default ?? raw.providers[0]!.id;
  if (!seen.has(def)) throw new Error(`${source}: default "${def}" is not a provider id`);
  return { default: def, providers: raw.providers, source, host };
}

export function loadRegistry(host?: Host): Registry {
  const path = registryPath();
  return parseRegistry(readFileSync(path, "utf8"), path, host, modelFor);
}

/** Providers usable on this host, minus anything disabled in the file or by the session. */
export function activeProviders(reg: Registry, sessionDisabled: Set<string> = new Set()): ProviderEntry[] {
  return reg.providers.filter((p) => {
    if (p.enabled === false) return false;
    if (p.hosts && !p.hosts.includes(reg.host)) return false;
    if (sessionDisabled.has(p.id)) return false;
    return true;
  });
}

export function findProvider(reg: Registry, id: string): ProviderEntry | undefined {
  return reg.providers.find((p) => p.id === id);
}
