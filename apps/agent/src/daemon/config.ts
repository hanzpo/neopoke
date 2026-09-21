import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import type { MatrixConfig } from "../matrix/client.ts";

export interface DaemonConfig {
  /** state dir: $NEOPOKE_HOME or ~/.neopoke */
  home: string;
  matrix: MatrixConfig;
  /** MXIDs allowed to talk to the bot. Others are ignored. */
  owners: string[];
  /** cwd for pi RPC sessions (a scratch workspace the agent can use). */
  workspace: string;
}

/** ~/.neopoke/matrix.json holds the bot login; NEOPOKE_OWNERS overrides the allowlist. */
export function loadConfig(): DaemonConfig {
  const dir = process.env.NEOPOKE_HOME ?? join(homedir(), ".neopoke");
  const matrix = JSON.parse(readFileSync(join(dir, "matrix.json"), "utf8")) as MatrixConfig;
  const owners = (process.env.NEOPOKE_OWNERS ?? "@hanz:hanzpo.com")
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
  const workspace = process.env.NEOPOKE_WORKSPACE ?? join(dir, "workspace");
  return { home: dir, matrix, owners, workspace };
}
