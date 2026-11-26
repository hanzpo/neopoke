import { checkIn, cellState, forget, pair, type D1Database } from "./cells.ts";
import { COOKIE, getUser, handleAuth, loginUrl, readCookie } from "./hanzpo-auth.ts";

interface R2Bucket {
  get(key: string): Promise<{ body: ReadableStream; httpEtag: string; size: number } | null>;
}

interface Env {
  ASSETS: { fetch: (req: Request) => Promise<Response> };
  DB: D1Database;
  CELLS: R2Bucket;
}

const OWNERS = ["hanznathanpo@gmail.com"];

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json", "cache-control": "no-store" } });

// The board is static files; its data comes from a daemon. The owner's daemon is on the
// tailnet; everyone else's is their own cell, reached through the tunnel it checks in with.
export default {
  async fetch(req: Request, env: Env): Promise<Response> {
    const url = new URL(req.url);
    if (url.hostname === "home.hanzpo.com" || url.hostname === "agents.hanzpo.com") {
      url.hostname = "hq.hanzpo.com";
      return Response.redirect(url.toString(), 301);
    }
    const auth = await handleAuth(req);
    if (auth) return auth;
    if (url.pathname === "/.auth/token") {
      const user = await getUser(req);
      if (!user) return json(401, { login: loginUrl(url.searchParams.get("return") || url.origin + "/") });
      const token = readCookie(req.headers.get("cookie"), COOKIE);
      const email = user.email.toLowerCase();
      if (OWNERS.includes(email)) return json(200, { token, email: user.email });
      return json(200, { token, email: user.email, cell: await cellState(env.DB, email) });
    }
    if (url.pathname === "/.cell/forget" && req.method === "POST") {
      const user = await getUser(req);
      if (!user) return json(401, {});
      await forget(env.DB, user.email.toLowerCase());
      return json(200, { cell: await cellState(env.DB, user.email.toLowerCase()) });
    }
    if (url.pathname === "/.cell/pair" && req.method === "POST") {
      const body = (await req.json().catch(() => ({}))) as { code?: string };
      const paired = body.code ? await pair(env.DB, body.code) : null;
      return paired ? json(200, paired) : json(404, { error: "That code is wrong or has expired. Get a new one on the board." });
    }
    if (url.pathname === "/.cell/checkin" && req.method === "POST") {
      const secret = req.headers.get("authorization")?.replace(/^Bearer /, "") ?? "";
      const body = (await req.json().catch(() => ({}))) as { url?: string };
      return (await checkIn(env.DB, secret, body.url ?? "")) ? json(200, {}) : json(403, { error: "unknown cell or bad tunnel URL" });
    }
    if (url.pathname === "/cell/neopoke-cell.tar.gz") {
      const obj = await env.CELLS.get("neopoke-cell.tar.gz");
      if (!obj) return new Response("Not found", { status: 404 });
      return new Response(obj.body, { headers: { "content-type": "application/gzip", "content-length": String(obj.size), etag: obj.httpEtag, "cache-control": "no-store" } });
    }
    const res = await env.ASSETS.fetch(req);
    // The SPA fallback would answer a missing hashed file with index.html, which the
    // browser then rejects as a script with a confusing MIME error.
    if (url.pathname.startsWith("/assets/") && res.headers.get("content-type")?.startsWith("text/html")) {
      return new Response("Not found", { status: 404, headers: { "cache-control": "no-store" } });
    }
    return res;
  },
};
