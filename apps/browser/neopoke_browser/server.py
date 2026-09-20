"""Loopback HTTP API over jev-ultrafast.

POST /browse  {"url": str, "goal": str, "max_steps": int?, "screenshot": bool?}
  -> {"status": "done"|"blocked"|"error", "url", "title", "text", "steps": [...],
      "elapsed_ms", "screenshot_path"?}
POST /fetch   {"url": str, "method": str?, "body": str?, "headers": {}?}
  -> {"status": int, "headers": {}, "text": str}
  Runs fetch() inside the logged-in Chrome profile (cookies included), so any
  site Hanz has logged into once is reachable as him, no scraping of shadow DOM.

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
from browser_harness.admin import ensure_daemon
from browser_harness.helpers import cdp

MAX_FETCH_CHARS = int(os.environ.get("NEOPOKE_FETCH_MAX_CHARS", "200000"))


def fetch_as_me(url, method="GET", body=None, headers=None):
    """Same-origin fetch from a background tab on the URL's origin, with the profile's cookies."""
    ensure_daemon()
    from urllib.parse import urlsplit

    origin = "{0.scheme}://{0.netloc}".format(urlsplit(url))
    target = cdp("Target.createTarget", url="about:blank", background=True)["targetId"]
    session = cdp("Target.attachToTarget", targetId=target, flatten=True)["sessionId"]
    try:
        # Navigate to the requested URL itself (an origin's root may bounce to SSO even
        # when logged in); the document then lives on the right origin for a same-origin fetch.
        cdp("Page.navigate", url=url, session_id=session)
        deadline = time.time() + 20
        val = ""
        while time.time() < deadline:
            r = cdp("Runtime.evaluate", session_id=session, returnByValue=True, expression="location.origin + ' ' + document.readyState")
            val = str(r.get("result", {}).get("value", ""))
            if val.startswith(origin) and val.endswith("complete"):
                break
            if val.endswith("complete") and not val.startswith(origin) and not val.startswith("null"):
                raise RuntimeError(f"redirected off-origin to {val.split()[0]} (not logged in, or session expired)")
            time.sleep(0.1)
        else:
            raise RuntimeError(f"tab never settled on {origin} (last: {val!r})")
        expr = (
            "(async()=>{const r=await fetch(%s,{method:%s,credentials:'include',headers:%s,body:%s});"
            "const h={};r.headers.forEach((v,k)=>h[k]=v);return {status:r.status,headers:h,text:(await r.text()).slice(0,%d)};})()"
        ) % (json.dumps(url), json.dumps(method), json.dumps(headers or {}), json.dumps(body) if body is not None else "undefined", MAX_FETCH_CHARS)
        r = cdp("Runtime.evaluate", session_id=session, awaitPromise=True, returnByValue=True, expression=expr, _response_timeout=60)
        if r.get("exceptionDetails"):
            raise RuntimeError(r["exceptionDetails"].get("text") or "fetch failed in page")
        return r["result"]["value"]
    finally:
        try:
            cdp("Target.closeTarget", targetId=target)
        except Exception:  # noqa: BLE001
            pass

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
        if self.path == "/fetch":
            try:
                n = int(self.headers.get("content-length") or 0)
                body = json.loads(self.rfile.read(n) or b"{}")
                if not body.get("url"):
                    return self._json(400, {"error": "url required"})
                with LOCK:
                    result = fetch_as_me(body["url"], body.get("method", "GET"), body.get("body"), body.get("headers"))
                return self._json(200, result)
            except Exception as e:  # noqa: BLE001
                traceback.print_exc()
                return self._json(500, {"error": f"{type(e).__name__}: {e}"[:500]})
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
