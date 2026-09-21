"""Loopback HTTP API over jev-ultrafast.

POST /browse  {"url": str, "goal": str, "max_steps": int?, "screenshot": bool?}
  -> {"status": "done"|"blocked"|"error", "url", "title", "text", "steps": [...],
      "elapsed_ms", "screenshot_path"?}
POST /fetch   {"url": str, "method": str?, "body": str?, "headers": {}?}
  -> {"status": int, "headers": {}, "text": str}
POST /screenshot {"url": str, "full_page": bool?, "selector": str?}
  -> PNG data as base64; selector takes precedence over full_page.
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
from urllib.parse import urlsplit

from jev_ultrafast import Agent
from browser_harness.admin import ensure_daemon
from browser_harness.helpers import cdp

MAX_FETCH_CHARS = int(os.environ.get("NEOPOKE_FETCH_MAX_CHARS", "200000"))
STATE_DIR = Path(os.environ.get("NEOPOKE_HOME", str(Path.home() / ".neopoke")))
COOKIE_FILE = Path(os.environ.get("NEOPOKE_COOKIE_FILE", str(STATE_DIR / "cookies.json")))
COOKIE_SAVE_EVERY_S = int(os.environ.get("NEOPOKE_COOKIE_SAVE_SECONDS", "300"))


def _browser_session():
    """A browser-level CDP session (cookie jar is per profile, not per tab)."""
    t = cdp("Target.createTarget", url="about:blank", background=True)["targetId"]
    s = cdp("Target.attachToTarget", targetId=t, flatten=True)["sessionId"]
    return t, s


def save_cookies():
    """Persist the whole cookie jar (including session cookies, which Chrome drops on restart)."""
    ensure_daemon()
    t, s = _browser_session()
    try:
        cookies = cdp("Network.getAllCookies", session_id=s).get("cookies", [])
    finally:
        cdp("Target.closeTarget", targetId=t)
    COOKIE_FILE.parent.mkdir(parents=True, exist_ok=True)
    tmp = COOKIE_FILE.with_suffix(".tmp")
    tmp.write_text(json.dumps({"saved_at": time.time(), "cookies": cookies}))
    tmp.chmod(0o600)
    tmp.replace(COOKIE_FILE)
    return len(cookies)


def restore_cookies():
    """After a Chrome restart the jar has only persistent cookies; put the saved session cookies back."""
    if not COOKIE_FILE.exists():
        return 0
    data = json.loads(COOKIE_FILE.read_text())
    saved = data.get("cookies", [])
    ensure_daemon()
    t, s = _browser_session()
    try:
        have = {(c["name"], c["domain"], c["path"]) for c in cdp("Network.getAllCookies", session_id=s).get("cookies", [])}
        missing = []
        for c in saved:
            if (c["name"], c["domain"], c["path"]) in have:
                continue
            item = {k: c[k] for k in ("name", "value", "domain", "path", "secure", "httpOnly") if k in c}
            if c.get("expires", -1) not in (-1, 0):
                if c["expires"] < time.time():
                    continue
                item["expires"] = c["expires"]
            if c.get("sameSite"):
                item["sameSite"] = c["sameSite"]
            missing.append(item)
        if missing:
            cdp("Network.setCookies", session_id=s, cookies=missing)
    finally:
        cdp("Target.closeTarget", targetId=t)
    return len(missing)


KEEPALIVE_URLS = [u.strip() for u in os.environ.get("NEOPOKE_KEEPALIVE_URLS", "").split(",") if u.strip()]
KEEPALIVE_EVERY_S = int(os.environ.get("NEOPOKE_KEEPALIVE_SECONDS", "600"))
ALERT_SCRIPT = Path(os.environ.get("NEOPOKE_REPO", "/opt/neopoke")) / "deploy" / "alert.sh"
_keepalive_bad = set()


def keepalive():
    """Touch logged-in sites periodically so idle-timeout sessions stay alive; alert once when one dies."""
    import subprocess

    while True:
        time.sleep(KEEPALIVE_EVERY_S)
        for url in KEEPALIVE_URLS:
            try:
                with LOCK:
                    r = fetch_as_me(url)
                status = r.get("status")
                if status in (401, 403):
                    raise RuntimeError(f"HTTP {status}")
                if url in _keepalive_bad:
                    _keepalive_bad.discard(url)
                    print(f"[browser] keepalive {url}: session back", flush=True)
            except Exception as e:  # noqa: BLE001
                print(f"[browser] keepalive {url}: {e}", flush=True)
                if url not in _keepalive_bad:
                    _keepalive_bad.add(url)
                    host = url.split("/")[2]
                    try:
                        subprocess.run([str(ALERT_SCRIPT), f"🔐 neo's login to {host} has expired ({e}). Log in again via chrome://inspect (see docs) so workers can use it.", "--force"], timeout=30, check=False)
                    except Exception as e2:  # noqa: BLE001
                        print(f"[browser] alert failed: {e2}", flush=True)


def _is_ours(url):
    """Tabs the sidecar opens: blank ones and API endpoints used as warm origin tabs."""
    return url == "about:blank" or "/api/" in url


def sweep_blank_tabs():
    """Close tabs we opened that aren't the current warm origin tabs (leaks from aborted
    calls and from previous sidecar processes, which forgot their warm tabs on restart)."""
    keep = {t for t, _ in ORIGIN_TABS.values()}
    closed = 0
    for t in cdp("Target.getTargets").get("targetInfos", []):
        if t.get("type") == "page" and _is_ours(t.get("url", "")) and t["targetId"] not in keep:
            try:
                cdp("Target.closeTarget", targetId=t["targetId"])
                closed += 1
            except Exception:  # noqa: BLE001
                pass
    return closed


def cookie_saver():
    while True:
        time.sleep(COOKIE_SAVE_EVERY_S)
        try:
            with LOCK:
                n = sweep_blank_tabs()
            if n:
                print(f"[browser] closed {n} leaked blank tab(s)", flush=True)
        except Exception as e:  # noqa: BLE001
            print(f"[browser] tab sweep failed: {e}", flush=True)
        try:
            with LOCK:
                n = save_cookies()
            print(f"[browser] saved {n} cookies", flush=True)
        except Exception as e:  # noqa: BLE001
            print(f"[browser] cookie save failed: {e}", flush=True)


ORIGIN_TABS = {}  # origin -> (targetId, sessionId): one warm tab per site so fetches skip navigation


def _origin_tab(origin, warm_url):
    """Reuse a background tab already sitting on `origin`; otherwise open one at warm_url."""
    ensure_daemon()
    hit = ORIGIN_TABS.get(origin)
    if hit:
        try:
            v = cdp("Runtime.evaluate", session_id=hit[1], returnByValue=True, expression="location.origin").get("result", {}).get("value")
            if v == origin:
                return hit[1]
        except Exception:  # noqa: BLE001
            pass
        ORIGIN_TABS.pop(origin, None)
    target = cdp("Target.createTarget", url="about:blank", background=True)["targetId"]
    session = cdp("Target.attachToTarget", targetId=target, flatten=True)["sessionId"]
    cdp("Page.navigate", url=warm_url, session_id=session)
    deadline = time.time() + 20
    val = ""
    while time.time() < deadline:
        r = cdp("Runtime.evaluate", session_id=session, returnByValue=True, expression="location.origin + ' ' + document.readyState")
        val = str(r.get("result", {}).get("value", ""))
        if val.startswith(origin) and val.endswith("complete"):
            ORIGIN_TABS[origin] = (target, session)
            return session
        if val.endswith("complete") and not val.startswith(origin) and not val.startswith("null") and not val.startswith("about"):
            cdp("Target.closeTarget", targetId=target)
            raise RuntimeError(f"redirected off-origin to {val.split()[0]} (not logged in, or session expired)")
        time.sleep(0.1)
    cdp("Target.closeTarget", targetId=target)
    raise RuntimeError(f"tab never settled on {origin} (last: {val!r})")


def fetch_as_me(url, method="GET", body=None, headers=None):
    """fetch() from a warm same-origin tab, with the profile's cookies. ~100ms after the first call per site."""
    from urllib.parse import urlsplit

    origin = "{0.scheme}://{0.netloc}".format(urlsplit(url))
    session = _origin_tab(origin, url)
    expr = (
        "(async()=>{const r=await fetch(%s,{method:%s,credentials:'include',headers:%s,body:%s});"
        "const h={};r.headers.forEach((v,k)=>h[k]=v);return {status:r.status,headers:h,text:(await r.text()).slice(0,%d)};})()"
    ) % (json.dumps(url), json.dumps(method), json.dumps(headers or {}), json.dumps(body) if body is not None else "undefined", MAX_FETCH_CHARS)
    r = cdp("Runtime.evaluate", session_id=session, awaitPromise=True, returnByValue=True, expression=expr, _response_timeout=60)
    if r.get("exceptionDetails"):
        ORIGIN_TABS.pop(origin, None)
        raise RuntimeError(r["exceptionDetails"].get("text") or "fetch failed in page")
    return r["result"]["value"]


LOCK = threading.Lock()
MAX_STEPS_DEFAULT = int(os.environ.get("NEOPOKE_BROWSE_MAX_STEPS", "40"))
MAX_WALL_S = int(os.environ.get("NEOPOKE_BROWSE_MAX_SECONDS", "300"))
SHOTS = Path(os.environ.get("NEOPOKE_BROWSE_SHOTS", str(STATE_DIR / "shots")))


def capture_screenshot(url, full_page=False, selector=None):
    """Deterministic CDP screenshot; supports viewport, full document, or one element."""
    parsed = urlsplit(url)
    if parsed.scheme not in ("http", "https") or not parsed.netloc or parsed.username or parsed.password:
        raise ValueError("screenshot URL must be HTTP(S) without embedded credentials")
    ensure_daemon()
    target = cdp("Target.createTarget", url="about:blank", background=True)["targetId"]
    session = cdp("Target.attachToTarget", targetId=target, flatten=True)["sessionId"]
    try:
        cdp("Page.enable", session_id=session)
        cdp("Page.navigate", url=url, session_id=session)
        deadline = time.time() + 30
        while time.time() < deadline:
            ready = cdp("Runtime.evaluate", session_id=session, returnByValue=True, expression="document.readyState")
            if ready.get("result", {}).get("value") == "complete":
                break
            time.sleep(.1)
        time.sleep(.5)
        clip = None
        if selector:
            expr = "(()=>{const e=document.querySelector(%s);if(!e)return null;const r=e.getBoundingClientRect();return {x:r.left+scrollX,y:r.top+scrollY,width:r.width,height:r.height,scale:1}})()" % json.dumps(selector)
            clip = cdp("Runtime.evaluate", session_id=session, returnByValue=True, expression=expr).get("result", {}).get("value")
            if not clip or clip["width"] <= 0 or clip["height"] <= 0:
                raise ValueError(f"selector not found or not visible: {selector}")
        elif full_page:
            size = cdp("Page.getLayoutMetrics", session_id=session)["contentSize"]
            clip = {"x": 0, "y": 0, "width": min(size["width"], 10000), "height": min(size["height"], 30000), "scale": 1}
        args = {"format": "png", "captureBeyondViewport": bool(clip), "fromSurface": True}
        if clip:
            args["clip"] = clip
        shot = cdp("Page.captureScreenshot", session_id=session, **args)
        final_url = cdp("Runtime.evaluate", session_id=session, returnByValue=True, expression="location.href").get("result", {}).get("value", url)
        return {"data": shot["data"], "url": final_url, "full_page": bool(full_page), "selector": selector}
    finally:
        try:
            cdp("Target.closeTarget", targetId=target)
        except Exception:  # noqa: BLE001
            pass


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
            return self._json(200, {"ok": True, "busy": LOCK.locked(), "cookie_file": COOKIE_FILE.exists()})
        self._json(404, {"error": "not found"})

    def do_POST(self):
        if self.path == "/cookies/save":
            try:
                with LOCK:
                    n = save_cookies()
                return self._json(200, {"saved": n})
            except Exception as e:  # noqa: BLE001
                return self._json(500, {"error": str(e)[:300]})
        if self.path == "/cookies/restore":
            try:
                with LOCK:
                    n = restore_cookies()
                return self._json(200, {"restored": n})
            except Exception as e:  # noqa: BLE001
                return self._json(500, {"error": str(e)[:300]})
        if self.path == "/screenshot":
            try:
                n = int(self.headers.get("content-length") or 0)
                body = json.loads(self.rfile.read(n) or b"{}")
                if not body.get("url"):
                    return self._json(400, {"error": "url required"})
                with LOCK:
                    result = capture_screenshot(body["url"], bool(body.get("full_page")), body.get("selector"))
                return self._json(200, result)
            except Exception as e:  # noqa: BLE001
                traceback.print_exc()
                return self._json(500, {"error": f"{type(e).__name__}: {e}"[:500]})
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
    # Chrome may have just (re)started with an empty session-cookie jar; refill it.
    try:
        n = restore_cookies()
        print(f"[browser] restored {n} saved cookie(s)", flush=True)
    except Exception as e:  # noqa: BLE001
        print(f"[browser] cookie restore skipped: {e}", flush=True)
    try:
        n = sweep_blank_tabs()
        if n:
            print(f"[browser] closed {n} tab(s) left by a previous sidecar", flush=True)
    except Exception as e:  # noqa: BLE001
        print(f"[browser] startup tab sweep skipped: {e}", flush=True)
    threading.Thread(target=cookie_saver, daemon=True).start()
    if KEEPALIVE_URLS:
        threading.Thread(target=keepalive, daemon=True).start()
        print(f"[browser] keepalive every {KEEPALIVE_EVERY_S}s for {len(KEEPALIVE_URLS)} url(s)", flush=True)
    srv = ThreadingHTTPServer(("127.0.0.1", port), Handler)
    print(f"[browser] jev-ultrafast sidecar on http://127.0.0.1:{port}", flush=True)
    srv.serve_forever()


if __name__ == "__main__":
    main()
