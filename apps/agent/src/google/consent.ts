// One-time consent flow, run ON THE LAPTOP (it needs a browser):
//   node --experimental-strip-types apps/agent/src/google/consent.ts
// Reads ~/.neopoke/google-client.json (Google Cloud > OAuth client, type "Desktop app"),
// opens the consent page, receives the code on a loopback port (PKCE), and writes
// ~/.neopoke/google-token.json. It then installs both files into the box's secrets dir
// over ssh (host alias NEOPOKE_SSH_HOST, default "neopoke"), checks the copies match, and
// asks the daemon whether Google now answers. The daemon rereads the token on every
// request, so no restart is needed. --no-install prints the commands instead.
import { createServer } from "node:http";
import { randomBytes, createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { spawn, spawnSync } from "node:child_process";
import { GOOGLE_SCOPES, readClientFile, type TokenFile } from "./auth.ts";

const dir = process.env.NEOPOKE_HOME ?? join(homedir(), ".neopoke");
const clientPath = join(dir, "google-client.json");
const tokenPath = join(dir, "google-token.json");
const client = readClientFile(clientPath);

const verifier = randomBytes(48).toString("base64url");
const challenge = createHash("sha256").update(verifier).digest("base64url");
const state = randomBytes(16).toString("hex");

const server = createServer();
await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
const port = (server.address() as { port: number }).port;
const redirect = `http://127.0.0.1:${port}/`;

const authUrl = new URL("https://accounts.google.com/o/oauth2/v2/auth");
authUrl.search = new URLSearchParams({
  client_id: client.client_id,
  redirect_uri: redirect,
  response_type: "code",
  scope: GOOGLE_SCOPES.join(" "),
  access_type: "offline",
  prompt: "consent",
  code_challenge: challenge,
  code_challenge_method: "S256",
  state,
}).toString();

console.log(`\nOpen this in your browser (trying to open it for you):\n\n${authUrl}\n`);
if (process.platform === "darwin") spawn("open", [authUrl.toString()], { stdio: "ignore" }).on("error", () => {});

const code = await new Promise<string>((resolve, reject) => {
  server.on("request", (req, res) => {
    const u = new URL(req.url ?? "/", redirect);
    const err = u.searchParams.get("error");
    const c = u.searchParams.get("code");
    if (err || !c || u.searchParams.get("state") !== state) {
      res.writeHead(400, { "content-type": "text/plain" }).end(`consent failed: ${err ?? "bad state"}`);
      reject(new Error(err ?? "bad state"));
      return;
    }
    res.writeHead(200, { "content-type": "text/html" }).end("<h2>neo is connected. You can close this tab.</h2>");
    resolve(c);
  });
});
server.close();

const res = await fetch("https://oauth2.googleapis.com/token", {
  method: "POST",
  headers: { "content-type": "application/x-www-form-urlencoded" },
  body: new URLSearchParams({
    client_id: client.client_id,
    client_secret: client.client_secret,
    code,
    code_verifier: verifier,
    grant_type: "authorization_code",
    redirect_uri: redirect,
  }),
});
const data: any = await res.json();
if (!res.ok || !data.refresh_token) {
  console.error("token exchange failed:", data);
  process.exit(1);
}
const token: TokenFile = {
  refresh_token: data.refresh_token,
  access_token: data.access_token,
  expiry: Date.now() + Number(data.expires_in ?? 3600) * 1000,
  scopes: String(data.scope ?? "")
    .split(" ")
    .filter(Boolean),
};
writeFileSync(tokenPath, JSON.stringify(token, null, 2), { mode: 0o600 });
console.log(`wrote ${tokenPath} (scopes: ${token.scopes!.length})\n`);

const host = process.env.NEOPOKE_SSH_HOST ?? "neopoke";
const secrets = "/home/neo/.neopoke/secrets";
const files = ["google-client.json", "google-token.json"];
const manual =
  `  for f in ${files.join(" ")}; do ssh ${host} "sudo -u neo sh -c 'umask 077; cat > ${secrets}/$f'" < ${dir}/$f || break; done\n` +
  `  ssh ${host} 'sudo sha256sum ${secrets}/google-*.json'   # must match: shasum -a 256 ${dir}/google-*.json`;
if (process.argv.includes("--no-install")) {
  console.log(`Install on the box (files land in ${secrets}, mode 600; the daemon picks them up on its next Google call):\n\n${manual}\n`);
  process.exit(0);
}

// A one-liner printed for copy-paste once failed without a word: the token never reached
// the box and neo kept using the revoked one. So install here, and check it landed.
const ssh = (cmd: string, input?: Buffer) => spawnSync("ssh", [host, cmd], { input, encoding: "utf8" });
const sha = (b: Buffer) => createHash("sha256").update(b).digest("hex");
for (const f of files) {
  const body = readFileSync(join(dir, f));
  const put = ssh(`sudo -u neo sh -c 'umask 077; cat > ${secrets}/${f}'`, body);
  const got = ssh(`sudo sha256sum ${secrets}/${f}`).stdout?.split(" ")[0];
  if (put.status !== 0 || got !== sha(body)) {
    console.error(`installing ${f} on ${host} failed${put.stderr ? `: ${put.stderr.trim()}` : ""}. Install by hand:\n\n${manual}\n`);
    process.exit(1);
  }
}
const status = ssh(
  `curl -s -H "authorization: Bearer $(sudo cat /home/neo/.neopoke/.api-token)" http://127.0.0.1:7331/email/status`,
).stdout;
let check: { connected?: boolean; error?: string } = {};
try {
  check = JSON.parse(status);
} catch {}
if (check.connected) console.log(`installed on ${host}; neo can reach Gmail and Calendar.`);
else {
  console.error(`installed on ${host}, but the daemon says: ${check.error ?? (status.trim() || "no answer from its API")}`);
  process.exit(1);
}
