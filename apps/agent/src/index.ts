// Placeholder daemon. Exists so the deploy pipeline has something to run
// and health-check. The real agent loop replaces this.
import { createServer } from "node:http";

const port = Number(process.env.PORT ?? 3000);
const sha = process.env.GIT_SHA ?? "dev";
const startedAt = Date.now();

const server = createServer((req, res) => {
  if (req.url === "/health") {
    res.setHeader("content-type", "application/json");
    res.end(
      JSON.stringify({
        ok: true,
        sha,
        uptimeSeconds: Math.floor((Date.now() - startedAt) / 1000),
      }),
    );
    return;
  }
  res.statusCode = 404;
  res.end();
});

server.listen(port, "0.0.0.0", () => {
  console.log(`neopoke agent ${sha} listening on :${port}`);
});

for (const sig of ["SIGINT", "SIGTERM"] as const) {
  process.on(sig, () => server.close(() => process.exit(0)));
}
