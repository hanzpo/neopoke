// Role -> model registry (models.yaml). Every call site that picks a model asks
// for a role here instead of hardcoding a model id.
import { readFileSync, existsSync } from "node:fs";
import { homedir } from "node:os";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import YAML from "yaml";

export const ROLES = ["gatekeeper", "ephemeral", "extract", "text_shim", "title"] as const;
export type Role = (typeof ROLES)[number];

export interface Models {
  roles: Record<Role, string>;
  fallbacks: Partial<Record<Role, string>>;
  sources: string[];
}

const MODEL_RE = /^[^/]+\/.+$/;

export function repoModelsPath(): string {
  return join(dirname(fileURLToPath(import.meta.url)), "..", "models.yaml");
}

export function userModelsPath(): string {
  return process.env.NEOPOKE_MODELS ?? join(process.env.NEOPOKE_HOME ?? join(homedir(), ".neopoke"), "models.yaml");
}

type Raw = { roles?: Partial<Record<string, string>>; fallbacks?: Partial<Record<string, string>> };

function parse(text: string, source: string): Raw {
  const raw = (YAML.parse(text) ?? {}) as Raw;
  for (const section of ["roles", "fallbacks"] as const) {
    for (const [role, model] of Object.entries(raw[section] ?? {})) {
      if (!(ROLES as readonly string[]).includes(role)) throw new Error(`${source}: unknown role "${role}" (known: ${ROLES.join(", ")})`);
      if (typeof model !== "string" || !MODEL_RE.test(model)) throw new Error(`${source}: ${section}.${role} must be "provider/model"`);
    }
  }
  return raw;
}

/** The repo file, with the per-machine override merged over it key by key. */
export function parseModels(base: string, override?: { text: string; source: string }, baseSource = "models.yaml"): Models {
  const b = parse(base, baseSource);
  const o = override ? parse(override.text, override.source) : {};
  const roles = { ...b.roles, ...o.roles } as Record<string, string>;
  for (const r of ROLES) if (!roles[r]) throw new Error(`${baseSource}: no model for role "${r}"`);
  return {
    roles: roles as Record<Role, string>,
    fallbacks: { ...b.fallbacks, ...o.fallbacks } as Partial<Record<Role, string>>,
    sources: override ? [baseSource, override.source] : [baseSource],
  };
}

export function loadModels(): Models {
  const base = repoModelsPath();
  const user = userModelsPath();
  const override = existsSync(user) ? { text: readFileSync(user, "utf8"), source: user } : undefined;
  const models = parseModels(readFileSync(base, "utf8"), override, base);
  const envGatekeeper = process.env.NEOPOKE_MODEL_GATEKEEPER?.trim();
  if (envGatekeeper) {
    if (!MODEL_RE.test(envGatekeeper)) throw new Error('NEOPOKE_MODEL_GATEKEEPER must be "provider/model"');
    models.roles.gatekeeper = envGatekeeper;
    models.sources.push("env:NEOPOKE_MODEL_GATEKEEPER");
  }
  return models;
}

/** The model for a role. Read fresh each call so an edited file applies to the next spawn. */
export function modelFor(role: Role): string {
  return loadModels().roles[role];
}
