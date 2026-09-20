"""Loopback HTTP API over jev-ultrafast.

POST /browse  {"url": str, "goal": str, "max_steps": int?, "screenshot": bool?}
  -> {"status": "done"|"blocked"|"error", "url", "title", "text", "steps": [...],
      "elapsed_ms", "screenshot_path"?}

One browse at a time (a single headless Chrome; Jev drives one tab). Requests
queue behind a lock so a worker never gets a half-shared browser.
"""

import base64
import json
import os
import threading
import time
import traceback
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

from jev_ultrafast import Agent

LOCK = threading.Lock()
MAX_STEPS_DEFAULT = int(os.environ.get("NEOPOKE_BROWSE_MAX_STEPS", "40"))
MAX_WALL_S = int(os.environ.get("NEOPOKE_BROWSE_MAX_SECONDS", "300"))
SHOTS = Path(os.environ.get("NEOPOKE_BROWSE_SHOTS", str(Path.home() / ".neopoke" / "shots")))


def browse(url, goal, max_steps=None, screenshot=False):
    max_steps = max_steps or MAX_STEPS_DEFAULT
    started = time.time()
    steps = []
    last = None
    with Agent(url, goal, screenshots=screenshot) as agent:
        for state in agent.run():
            last = state
            h = state["history"][-1] if state["history"] else {}
            steps.append(
                {
                    "action": h.get("action"),
                    "target": h.get("target"),
                    "text": h.get("text"),
                    "url": state["page"]["url"],
                    "elapsed_ms": state["elapsed_ms"],
                }
            )
            if len(steps) >= max_steps or time.time() - started > MAX_WALL_S:
                break
        if last is None:
            last = agent.snapshot()
        page = last["page"]
        out = {
            "status": last["status"] if last["status"] in ("done", "blocked") else "stopped",
            "url": page["url"],
            "title": page["title"],
            "text": page["text"][:8000],
            "steps": steps,
            "elapsed_ms": last["elapsed_ms"],
        }
        if screenshot and page.get("screenshot"):
            SHOTS.mkdir(parents=True, exist_ok=True)
            p = SHOTS / f"{int(started)}.jpg"
            p.write_bytes(base64.b64decode(page["screenshot"]))
            out["screenshot_path"] = str(p)
        return out


class Handler(BaseHTTPRequestHandler):
    def _json(self, code, body):
        data = json.dumps(body).encode()
        self.send_response(code)
        self.send_header("content-type", "application/json")
        self.send_header("content-length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, fmt, *args):  # quieter default logging
        print("[browser]", fmt % args, flush=True)

    def do_GET(self):
        if self.path == "/health":
            return self._json(200, {"ok": True, "busy": LOCK.locked()})
        self._json(404, {"error": "not found"})

    def do_POST(self):
        if self.path != "/browse":
            return self._json(404, {"error": "not found"})
        try:
            n = int(self.headers.get("content-length") or 0)
            body = json.loads(self.rfile.read(n) or b"{}")
            url, goal = body.get("url"), body.get("goal")
            if not url or not goal:
                return self._json(400, {"error": "url and goal required"})
            with LOCK:
                result = browse(url, goal, body.get("max_steps"), bool(body.get("screenshot")))
            self._json(200, result)
        except Exception as e:  # noqa: BLE001
            traceback.print_exc()
            self._json(500, {"status": "error", "error": f"{type(e).__name__}: {e}"[:500]})


def main():
    port = int(os.environ.get("NEOPOKE_BROWSER_PORT", "7332"))
    srv = ThreadingHTTPServer(("127.0.0.1", port), Handler)
    print(f"[browser] jev-ultrafast sidecar on http://127.0.0.1:{port}", flush=True)
    srv.serve_forever()


if __name__ == "__main__":
    main()
