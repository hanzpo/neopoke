import { COOKIE, getUser, handleAuth, loginUrl, readCookie } from "./hanzpo-auth.ts";

interface Env {
  ASSETS: { fetch: (req: Request) => Promise<Response> };
}

const ALLOW = ["hanznathanpo@gmail.com"];

// The board is static files; its data comes from the daemon over the tailnet. This
// Worker only does sign-in through auth.hanzpo.com and hands the page its token, which
// the page sends to the daemon (the cookie can't reach the tailnet).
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
      const json = (status: number, body: unknown) =>
        new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json", "cache-control": "no-store" } });
      if (!user || !ALLOW.includes(user.email.toLowerCase())) return json(401, { login: loginUrl(url.searchParams.get("return") || url.origin + "/") });
      return json(200, { token: readCookie(req.headers.get("cookie"), COOKIE), email: user.email });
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
