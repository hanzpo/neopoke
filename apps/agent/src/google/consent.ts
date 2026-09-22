// One-time consent flow, run ON THE LAPTOP (it needs a browser):
//   node --experimental-strip-types apps/agent/src/google/consent.ts
// Reads ~/.neopoke/google-client.json (Google Cloud > OAuth client, type "Desktop app"),
// opens the consent page, receives the code on a loopback port (PKCE), and writes
// ~/.neopoke/google-token.json. It then prints the command that installs both files
// into the box's secrets dir. Nothing here runs on the server.
import { createServer } from "node:http";
import { randomBytes, createHash } from "node:crypto";
import { writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { spawn } from "node:child_process";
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
console.log(`Install on the box (files land in /home/neo/.neopoke/secrets, mode 600, then the daemon restarts):\n`);
console.log(
  `  for f in google-client.json google-token.json; do ssh neopoke "sudo -u neo sh -c 'umask 077; cat > /home/neo/.neopoke/secrets/$f'" < ${dir}/$f; done && ssh neopoke sudo systemctl restart neopoke\n`,
);
