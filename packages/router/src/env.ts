import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

/** Load KEY=value lines from ~/.neopoke/.env into process.env (existing vars win). */
export function loadNeopokeEnv(path = join(process.env.NEOPOKE_HOME ?? join(homedir(), ".neopoke"), ".env")): string[] {
  let text: string;
  try {
    text = readFileSync(path, "utf8");
  } catch {
    return [];
  }
  const loaded: string[] = [];
  for (const raw of text.split("\n")) {
    const line = raw.trim();
    if (!line || line.startsWith("#")) continue;
    const eq = line.indexOf("=");
    if (eq <= 0) continue;
    const key = line
      .slice(0, eq)
      .trim()
      .replace(/^export\s+/, "");
    let val = line.slice(eq + 1).trim();
    if ((val.startsWith('"') && val.endsWith('"')) || (val.startsWith("'") && val.endsWith("'"))) val = val.slice(1, -1);
    if (process.env[key] === undefined) {
      process.env[key] = val;
      loaded.push(key);
    }
  }
  return loaded;
}
