"""Loopback HTTP API over one headless Chrome, for neo's workers and recipes.

    GET  /health      -> {"ok", "busy", "cookie_file"}
    POST /fetch       {"url", "method"?, "body"?, "headers"?, "no_relogin"?}
                      -> {"status", "url", "redirected", "headers", "text"}
                      Runs fetch() inside the logged-in profile, so anything neo has a
                      session for is readable as Hanz. Self-heals an expired session.
    POST /login       {"url", "username", "password", "done_origin", "timeout_s"?}
                      -> scripted username/password/Duo login, then saves cookies.
    POST /login/code  {"code"} -> hands the running login the Duo passcode Hanz was texted.
    GET  /login/status -> what the running (or last) login is doing, for the board.
    GET  /login/shot   -> the latest JPEG of that login's tab.
    POST /session     {"url"} -> {"ok", "url"}: does the profile get straight through
                      this login URL? A read-only probe; never starts a login.
    POST /browse      {"url", "goal", "max_steps"?, "screenshot"?}
                      -> jev-ultrafast drives the page toward a goal.
    POST /screenshot  {"url", "full_page"?, "selector"?}  -> PNG as base64.
    POST /cookies/save | /cookies/restore

One Chrome, one lock: requests queue so a worker never gets a half-shared browser.
Pure page logic (is this really a login page, which username does this IdP want) lives
in pagelogic.py so it can be tested without a browser.
"""

import base64
import json
import os
import subprocess
import threading
import time
import traceback
import urllib.error
import urllib.request
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

from browser_harness.admin import ensure_daemon
from browser_harness.helpers import cdp

from .pagelogic import (
    LOGIN_ERROR_RE,
    LoginProgress,
    PasscodeSlot,
    TRUST_PROMPT_RE,
    browse_hit_login,
    is_idempotent,
    login_landed,
    is_safe_http_url,
    needs_login,
    origin_of,
    passcode_of,
    username_for_page,
)

# ---- configuration ----------------------------------------------------------------

STATE_DIR = Path(os.environ.get("NEOPOKE_HOME", str(Path.home() / ".neopoke")))
COOKIE_FILE = Path(os.environ.get("NEOPOKE_COOKIE_FILE", str(STATE_DIR / "cookies.json")))
SHOTS = Path(os.environ.get("NEOPOKE_BROWSE_SHOTS", str(STATE_DIR / "shots")))
ALERT_SCRIPT = Path(os.environ.get("NEOPOKE_REPO", "/opt/neopoke")) / "deploy" / "alert.sh"
DAEMON_URL = os.environ.get("NEOPOKE_DAEMON_URL", "http://127.0.0.1:7331")

MAX_FETCH_CHARS = int(os.environ.get("NEOPOKE_FETCH_MAX_CHARS", "200000"))
COOKIE_SAVE_EVERY_S = int(os.environ.get("NEOPOKE_COOKIE_SAVE_SECONDS", "300"))
KEEPALIVE_URLS = [u.strip() for u in os.environ.get("NEOPOKE_KEEPALIVE_URLS", "").split(",") if u.strip()]
# D2L drops an idle session in ~5 minutes: measured, a 60s poll held one alive for 11+
# minutes with unchanged cookies, a 240s gap survived, and 600s found it dead every
# cycle and forced a full SSO login. Stay well inside that window.
KEEPALIVE_EVERY_S = int(os.environ.get("NEOPOKE_KEEPALIVE_SECONDS", "180"))
MAX_STEPS_DEFAULT = int(os.environ.get("NEOPOKE_BROWSE_MAX_STEPS", "40"))
MAX_WALL_S = int(os.environ.get("NEOPOKE_BROWSE_MAX_SECONDS", "300"))
VERBOSE = os.environ.get("NEOPOKE_BROWSER_VERBOSE", "") not in ("", "0", "false")

LOCK = threading.Lock()


class SessionExpired(RuntimeError):
    """The profile is not logged in to this origin any more."""


# ---- logging ----------------------------------------------------------------------
# Routine success is silent: this log is read when something is wrong, and a line every
# few minutes ("saved 30 cookies") buries the lines that matter.


def log(msg):
    print(f"[browser] {time.strftime('%H:%M:%S')} {msg}", flush=True)


def debug(msg):
    if VERBOSE:
        log(msg)


# ---- chrome plumbing --------------------------------------------------------------

ORIGIN_TABS = {}  # origin -> (targetId, sessionId): one warm tab per site, so fetches skip navigation
OUR_TABS = set()  # every targetId the sidecar opened, so the sweeper never touches a tab it doesn't own
TABS_FILE = Path(os.environ.get("NEOPOKE_SIDECAR_TABS", str(STATE_DIR / "sidecar-tabs.json")))
_tabs_lock = threading.Lock()


def own(target, mine=True):
    """Record that the sidecar opened (or closed) a tab, on disk too, so after a restart it
    closes only its own leftovers and never the tabs the daemon keeps for Hanz."""
    with _tabs_lock:
        (OUR_TABS.add if mine else OUR_TABS.discard)(target)
        try:
            TABS_FILE.parent.mkdir(parents=True, exist_ok=True)
            TABS_FILE.write_text(json.dumps(sorted(OUR_TABS)))
        except OSError:
            pass


def owned_before():
    """The tabs a previous sidecar process opened."""
    try:
        return set(json.loads(TABS_FILE.read_text()))
    except (OSError, ValueError):
        return set()


@contextmanager
def tab(url="about:blank", background=True):
    """A throwaway CDP tab, always closed. Yields the session id."""
    ensure_daemon()
    target = cdp("Target.createTarget", url=url, background=background)["targetId"]
    own(target)
    try:
        yield cdp("Target.attachToTarget", targetId=target, flatten=True)["sessionId"]
    finally:
        close_tab(target)


def close_tab(target):
    own(target, mine=False)
    try:
        cdp("Target.closeTarget", targetId=target)
    except Exception:  # noqa: BLE001  (already gone)
        pass


def js(session, expr, **kw):
    """Evaluate an expression in a tab and return its value, raising on a JS exception."""
    r = cdp("Runtime.evaluate", session_id=session, returnByValue=True, expression=expr, **kw)
    if r.get("exceptionDetails"):
        raise RuntimeError(r["exceptionDetails"].get("text") or "js error")
    return r.get("result", {}).get("value")


def sweep_our_tabs(startup=False, before=None):
    """Close tabs this process opened and no longer uses.

    At startup that includes what a previous sidecar process left (its warm tabs, or a
    tab an aborted call abandoned), from the list it kept on disk. Tabs it didn't open,
    such as the ones the daemon fills job applications in for Hanz, are left alone.
    Extra blank tabs go, keeping one so Chrome always has a page."""
    warm = {t for t, _ in ORIGIN_TABS.values()}
    if before is None:
        before = owned_before() if startup else set()
    closed, blanks = 0, []
    for t in cdp("Target.getTargets").get("targetInfos", []):
        tid, url = t["targetId"], t.get("url", "")
        if t.get("type") != "page" or tid in warm:
            continue
        if url == "about:blank":
            blanks.append(tid)
        elif tid in OUR_TABS or tid in before:
            close_tab(tid)
            closed += 1
    for tid in blanks[1:]:  # one blank tab stays, so Chrome is never left with none
        close_tab(tid)
        closed += 1
    if startup and before:
        # Persist the cleaned set even if prior targets were already gone from Chrome.
        with _tabs_lock:
            try:
                TABS_FILE.parent.mkdir(parents=True, exist_ok=True)
                TABS_FILE.write_text(json.dumps(sorted(OUR_TABS)))
            except OSError:
                pass
    return closed


def clear_origin_tabs():
    """Close and forget all cached warm origin tabs."""
    for target, _ in list(ORIGIN_TABS.values()):
        close_tab(target)
    ORIGIN_TABS.clear()


# ---- cookies ----------------------------------------------------------------------


def save_cookies():
    """Persist the whole jar, including session cookies, which Chrome drops on restart."""
    with tab() as session:
        cookies = cdp("Network.getAllCookies", session_id=session).get("cookies", [])
    COOKIE_FILE.parent.mkdir(parents=True, exist_ok=True)
    tmp = COOKIE_FILE.with_suffix(".tmp")
    tmp.write_text(json.dumps({"saved_at": time.time(), "cookies": cookies}))
    tmp.chmod(0o600)
    tmp.replace(COOKIE_FILE)
    return len(cookies)


def restore_cookies():
    """After a Chrome restart the jar holds only persistent cookies; put the rest back."""
    if not COOKIE_FILE.exists():
        return 0
    saved = json.loads(COOKIE_FILE.read_text()).get("cookies", [])
    with tab() as session:
        have = {(c["name"], c["domain"], c["path"]) for c in cdp("Network.getAllCookies", session_id=session).get("cookies", [])}
        missing = []
        for c in saved:
            if (c["name"], c["domain"], c["path"]) in have:
                continue
            item = {k: c[k] for k in ("name", "value", "domain", "path", "secure", "httpOnly") if k in c}
            expires = c.get("expires", -1)
            if expires not in (-1, 0):
                if expires < time.time():
                    continue
                item["expires"] = expires
            if c.get("sameSite"):
                item["sameSite"] = c["sameSite"]
            missing.append(item)
        if missing:
            cdp("Network.setCookies", session_id=session, cookies=missing)
    return len(missing)


def cookie_saver():
    while True:
        time.sleep(COOKIE_SAVE_EVERY_S)
        for what, fn in (("tab sweep", sweep_our_tabs), ("cookie save", save_cookies)):
            try:
                with LOCK:
                    n = fn()
                debug(f"{what}: {n}")
            except Exception as e:  # noqa: BLE001
                log(f"{what} failed: {e}")


# ---- fetching as Hanz -------------------------------------------------------------

_FETCH_JS = (
    "(async()=>{const r=await fetch(%s,{method:%s,credentials:'include',headers:%s,body:%s});"
    "const h={};r.headers.forEach((v,k)=>h[k]=v);"
    "return {status:r.status,url:r.url,redirected:r.redirected,headers:h,text:(await r.text()).slice(0,%d)};})()"
)


def origin_tab(origin, warm_url):
    """Reuse the warm tab for this origin, else open one. Raises SessionExpired if the
    site bounces us to an identity provider, which means the profile is logged out."""
    hit = ORIGIN_TABS.get(origin)
    if hit:
        try:
            if js(hit[1], "location.origin") == origin:
                return hit[1]
        except Exception:  # noqa: BLE001  (tab died)
            pass
        ORIGIN_TABS.pop(origin, None)
        close_tab(hit[0])

    ensure_daemon()
    target = cdp("Target.createTarget", url="about:blank", background=True)["targetId"]
    own(target)
    try:
        session = cdp("Target.attachToTarget", targetId=target, flatten=True)["sessionId"]
        cdp("Page.navigate", url=warm_url, session_id=session)
        deadline, seen = time.time() + 20, ""
        while time.time() < deadline:
            seen = str(js(session, "location.origin + ' ' + document.readyState") or "")
            if seen.startswith(origin) and seen.endswith("complete"):
                ORIGIN_TABS[origin] = (target, session)
                return session
            settled_elsewhere = seen.endswith("complete") and not seen.startswith((origin, "null", "about"))
            if settled_elsewhere:
                raise SessionExpired(f"{origin} redirected to {seen.split()[0]}")
            time.sleep(0.1)
        raise RuntimeError(f"tab never settled on {origin} (last: {seen!r})")
    except Exception:
        close_tab(target)
        raise


def fetch_as_me(url, method="GET", body=None, headers=None):
    """fetch() from a warm same-origin tab, with the profile's cookies (~100ms once warm)."""
    origin = origin_of(url)
    session = origin_tab(origin, url)
    expr = _FETCH_JS % (
        json.dumps(url),
        json.dumps(method),
        json.dumps(headers or {}),
        json.dumps(body) if body is not None else "undefined",
        MAX_FETCH_CHARS,
    )
    try:
        return js(session, expr, awaitPromise=True, _response_timeout=60)
    except Exception:
        evicted = ORIGIN_TABS.pop(origin, None)  # poisoned tab; next call opens a fresh one
        if evicted:
            close_tab(evicted[0])
        raise


def daemon_post(path, payload, timeout):
    """POST to the daemon's API as the sidecar. Raises on any failure."""
    token = (STATE_DIR / ".api-token").read_text().strip()
    req = urllib.request.Request(
        DAEMON_URL + path,
        data=json.dumps(payload).encode(),
        method="POST",
        headers={"authorization": f"Bearer {token}", "content-type": "application/json"},
    )
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return r.status


def ask_daemon_relogin(host, wait=False):
    """The daemon owns the credentials, so it drives the login (calling /login back here).
    wait=True blocks until the attempt finished, so the caller must NOT hold LOCK."""
    path = "/sites/login" if wait else "/sites/relogin"
    try:
        # A login can wait minutes for Hanz to send the Duo passcode.
        return daemon_post(path, {"host": host}, 300 if wait else 10) < 300
    except urllib.error.HTTPError as e:
        # 404 just means neo has no credentials for this host, which is the normal case
        # for any third-party redirect; only a real failure is worth a line.
        (debug if e.code == 404 else log)(f"re-login for {host}: {e}")
        return False
    except Exception as e:  # noqa: BLE001
        log(f"re-login request for {host} failed: {e}")
        return False


def fetch_healing(url, method="GET", body=None, headers=None, allow_relogin=True):
    """Fetch, and if the session turns out to be gone, log back in and try once more.
    Only idempotent requests are replayed: re-sending a POST could act twice."""
    try:
        with LOCK:
            result = fetch_as_me(url, method, body, headers)
        expired = needs_login(result, url)
    except SessionExpired:
        result, expired = None, True

    if not expired or not allow_relogin or not is_idempotent(method):
        if result is None:
            raise SessionExpired(f"not logged in to {origin_of(url)}")
        return result

    host = origin_of(url).split("//")[-1]
    log(f"{host}: session expired, re-logging in")
    if not ask_daemon_relogin(host, wait=True):
        if result is None:
            raise SessionExpired(f"not logged in to {host} and re-login failed")
        return result
    with LOCK:
        clear_origin_tabs()  # warm tabs predate the new session
        return fetch_as_me(url, method, body, headers)


# ---- keepalive --------------------------------------------------------------------

_keepalive_broken = set()
_keepalive_skip = {}  # url -> cycles left to skip, so a site that cannot recover stays quiet


def alert(text):
    try:
        subprocess.run([str(ALERT_SCRIPT), text, "--force"], timeout=30, check=False)
    except Exception as e:  # noqa: BLE001
        log(f"alert failed: {e}")


def keepalive():
    """Touch logged-in sites often enough that their sessions never go idle. A failure
    triggers one re-login; if that does not fix it, Hanz hears once and the site is
    left alone for an hour rather than retried (and announced) every cycle."""
    while True:
        time.sleep(KEEPALIVE_EVERY_S)
        for url in KEEPALIVE_URLS:
            if _keepalive_skip.get(url, 0) > 0:
                _keepalive_skip[url] -= 1
                continue
            try:
                result = fetch_healing(url)
                healthy = not needs_login(result, url)
            except Exception as e:  # noqa: BLE001
                healthy = False
                log(f"keepalive {url}: {e}")
            if healthy:
                if url in _keepalive_broken:
                    _keepalive_broken.discard(url)
                    log(f"keepalive {url}: session back")
                continue
            _keepalive_skip[url] = max(1, 3600 // max(1, KEEPALIVE_EVERY_S))
            if url not in _keepalive_broken:
                _keepalive_broken.add(url)
                host = origin_of(url).split("//")[-1]
                alert(f"🔐 neo lost its session to {host} and could not get it back. Leaving it alone for an hour.")


# ---- screenshots ------------------------------------------------------------------


def wait_for_load(session, timeout_s=30):
    deadline = time.time() + timeout_s
    while time.time() < deadline:
        if js(session, "document.readyState") == "complete":
            return True
        time.sleep(0.1)
    return False


def capture_screenshot(url, full_page=False, selector=None):
    """Deterministic CDP screenshot: viewport, whole document, or a single element."""
    if not is_safe_http_url(url):
        raise ValueError("screenshot URL must be HTTP(S) without embedded credentials")
    # Foreground: a background tab has no compositor surface, so captureScreenshot
    # sits there until the CDP call times out.
    with tab(background=False) as session:
        cdp("Page.enable", session_id=session)
        cdp("Page.bringToFront", session_id=session)
        cdp("Page.navigate", url=url, session_id=session)
        wait_for_load(session)
        time.sleep(0.5)  # let late paint settle
        clip = None
        if selector:
            expr = (
                "(()=>{const e=document.querySelector(%s);if(!e)return null;const r=e.getBoundingClientRect();"
                "return {x:r.left+scrollX,y:r.top+scrollY,width:r.width,height:r.height,scale:1}})()"
            ) % json.dumps(selector)
            clip = js(session, expr)
            if not clip or clip["width"] <= 0 or clip["height"] <= 0:
                raise ValueError(f"selector not found or not visible: {selector}")
        elif full_page:
            size = cdp("Page.getLayoutMetrics", session_id=session)["contentSize"]
            clip = {"x": 0, "y": 0, "width": min(size["width"], 10000), "height": min(size["height"], 30000), "scale": 1}
        args = {"format": "png", "captureBeyondViewport": bool(clip), "fromSurface": True}
        if clip:
            args["clip"] = clip
        shot = cdp("Page.captureScreenshot", session_id=session, _response_timeout=45, **args)
        return {
            "data": shot["data"],
            "url": js(session, "location.href") or url,
            "full_page": bool(full_page),
            "selector": selector,
        }


# ---- scripted login ---------------------------------------------------------------
# Deterministic: no model. Fills whatever the current page asks for and submits, until
# the tab lands on done_origin. Credentials arrive per request from the daemon and are
# never stored here. Screenshots of each page are kept in memory and only written to
# disk if the login fails, so a working login leaves nothing behind.

_BTN_SEL = "button, input[type=submit], input[type=button], a[role=button], [role=button], span.submit, #submitButton, .submit"

_INSPECT_JS = r"""
(() => {
  const vis = (e) => { const r = e.getBoundingClientRect(); const st = getComputedStyle(e); return r.width > 0 && r.height > 0 && st.visibility !== 'hidden' && st.display !== 'none'; };
  const skip = ['hidden', 'submit', 'button', 'checkbox', 'radio'];
  const inputs = [...document.querySelectorAll('input')].filter(e => vis(e) && !e.disabled && !skip.includes(e.type))
    .map(e => ({ type: e.type, name: e.name, id: e.id, placeholder: e.placeholder }));
  const buttons = [...document.querySelectorAll(%s)].filter(vis).map(e => ({ text: (e.innerText || e.value || '').trim().slice(0, 60), id: e.id }));
  const iframes = [...document.querySelectorAll('iframe')].filter(vis).map(f => f.src || '');
  return { href: location.href, origin: location.origin, title: document.title,
           text: (document.body ? document.body.innerText : '').replace(/\s+/g, ' ').slice(0, 800),
           inputs, buttons, iframes };
})()
""" % json.dumps(_BTN_SEL)

_VISIBLE_TEXT_INPUT = "[...document.querySelectorAll('input')].find(e => ['text','email','tel',''].includes(e.type) && e.getBoundingClientRect().width > 0 && !e.disabled)"
_VISIBLE_PASSWORD = "[...document.querySelectorAll('input[type=password]')].find(e => e.getBoundingClientRect().width > 0)"
_SUBMIT_WORDS = r"log ?in|sign ?in|submit|continue|next|^ok$"


def type_into(session, element_js, value):
    """Focus a field and type through CDP, so frameworks see real key events."""
    if not js(session, "(() => { const e = %s; if (!e) return false; e.focus(); e.value = ''; return true; })()" % element_js):
        raise RuntimeError("field not found")
    cdp("Input.insertText", session_id=session, text=value)


def click_matching(session, pattern):
    """Click the first visible control whose text, id or class matches."""
    return js(session, r"""(() => {
      const vis = (e) => { const r = e.getBoundingClientRect(); return r.width > 0 && r.height > 0; };
      const re = new RegExp(%s, 'i');
      const b = [...document.querySelectorAll(%s)].filter(vis).find(e => re.test((e.innerText || e.value || '') + ' ' + e.id + ' ' + e.className));
      if (!b) return false; b.click(); return true; })()""" % (json.dumps(pattern), json.dumps(_BTN_SEL)))


def click_choice(session, pattern):
    """Click the innermost visible control whose own text matches. Duo's method list is
    made of links and list items, which click_matching does not look at."""
    return js(session, r"""(() => {
      const vis = (e) => { const r = e.getBoundingClientRect(); return r.width > 0 && r.height > 0; };
      const re = new RegExp(%s, 'i');
      const hits = [...document.querySelectorAll(%s)].filter(e => vis(e) && re.test(e.innerText || e.value || ''));
      const inner = hits.filter(e => !hits.some(o => o !== e && e.contains(o)));
      if (!inner.length) return false; inner[0].click(); return true; })()""" % (json.dumps(pattern), json.dumps(_BTN_SEL + ", a, li, [role=link], [role=option]")))


def press_enter(session):
    for kind in ("keyDown", "keyUp"):
        cdp("Input.dispatchKeyEvent", session_id=session, type=kind, key="Enter", code="Enter", windowsVirtualKeyCode=13, **({"text": "\r"} if kind == "keyDown" else {}))


def submit_form(session):
    """Submit however this page wants it: a control, Enter, or the form itself."""
    if click_matching(session, _SUBMIT_WORDS):
        return "clicked"
    press_enter(session)
    time.sleep(1.5)
    if js(session, "(() => { const f = document.querySelector('form'); if (!f) return false; try { (f.requestSubmit || f.submit).call(f); return true; } catch (e) { return false; } })()"):
        return "enter + form.submit()"
    return "enter"


def duo_session(page):
    """Duo runs either in this tab (universal prompt) or in a cross-origin iframe, which
    CDP exposes as its own target."""
    if "duosecurity" in page["href"]:
        return None  # same tab; caller already has the session
    if not any("duosecurity" in f for f in page["iframes"]):
        return False  # no Duo on this page at all
    for t in cdp("Target.getTargets").get("targetInfos", []):
        if t.get("type") == "iframe" and "duosecurity" in t.get("url", ""):
            return cdp("Target.attachToTarget", targetId=t["targetId"], flatten=True)["sessionId"]
    return False


def fill_credentials(session, page, username, password, done, trail):
    """Type whatever this page is asking for and submit. Returns True if we submitted."""
    text_inputs = [i for i in page["inputs"] if i["type"] in ("text", "email", "tel", "")]
    passwords = [i for i in page["inputs"] if i["type"] == "password"]

    if text_inputs and done["username"] < 3 and not (passwords and done["username"]):
        name = username_for_page(username, page["text"])
        type_into(session, _VISIBLE_TEXT_INPUT, name)
        done["username"] += 1
        trail.append(f"username typed ({name})")
        PROGRESS.step(f"Typed the username ({name})", "signing_in")
    if passwords and done["password"] < 3:
        type_into(session, _VISIBLE_PASSWORD, password)
        done["password"] += 1
        trail.append("password typed")
        PROGRESS.step("Typed the password", "signing_in")

    ready = (text_inputs or passwords) and (done["username"] or done["password"])
    if ready and (passwords or not text_inputs or not done["password"]):
        trail.append(f"submitted ({submit_form(session)})")
        return True
    return False


PASSCODE = PasscodeSlot()
PROGRESS = LoginProgress()
LIVE_SHOT_EVERY_S = 1.5


def live_shot(session):
    """A small JPEG of the login tab for the board; a failed capture just skips a frame."""
    try:
        PROGRESS.shot(cdp("Page.captureScreenshot", session_id=session, format="jpeg", quality=55, _response_timeout=10)["data"])
    except Exception:  # noqa: BLE001
        pass


def where(href):
    """host/path of a page, for a progress step."""
    rest = href.split("//", 1)[-1].split("?", 1)[0]
    return rest[:80]

_DUO_INPUT = "[...document.querySelectorAll('input')].find(e => !['hidden','checkbox','radio','submit','button'].includes(e.type) && e.getBoundingClientRect().width > 0 && !e.disabled)"


def enter_passcode(session, code, trail):
    type_into(session, _DUO_INPUT, code)
    if not click_matching(session, r"verify|submit|continue|log ?in"):
        press_enter(session)
    trail.append("passcode entered")
    PROGRESS.step("Entered the passcode", "verifying")


def handle_duo(session, page, done, trail, site_host):
    """Approve the trusted-device prompt and get Duo to text Hanz a passcode, which he
    sends to neo. Duo opens on the last method used; if that is not the text, go through
    "Other options" to it. Returns a reason string when Duo wants something neo cannot do."""
    duo = duo_session(page)
    if duo is False:
        return False
    target = session if duo is None else duo
    try:
        state = js(target, _INSPECT_JS) or {}
    except Exception as e:  # noqa: BLE001
        trail.append(f"duo frame unreadable: {e}")
        return False
    text = state.get("text") or ""
    if TRUST_PROMPT_RE.search(text) and done["trust"] < 2 and click_matching(target, r"yes,? this is my device|trust"):
        done["trust"] += 1
        trail.append("trusted this device")
        PROGRESS.step("Told Duo this is a trusted device", "duo")
        return True
    # Picking the text from the method list may send it at once and show the code box.
    texted = done["pick"] and state.get("inputs")
    if not done["sms"] and (texted or click_choice(target, r"^\s*send a passcode\*?\s*$")):
        done["sms"] += 1
        trail.append("text passcode requested")
        PROGRESS.step("Duo texted you a passcode", "code")
        try:
            daemon_post("/sites/code-sent", {"host": site_host}, 10)
        except Exception as e:  # noqa: BLE001
            log(f"could not tell the daemon a passcode was texted: {e}")
        return True
    if not done["sms"] and done["other"] and done["pick"] < 2 and click_choice(target, r"text message passcode"):
        done["pick"] += 1
        trail.append("picked the text passcode")
        PROGRESS.step("Picked the text message passcode", "duo")
        return True
    if not done["sms"] and done["other"] < 2 and click_choice(target, r"^\s*other options\s*$"):
        done["other"] += 1
        trail.append("asked Duo for other options")
        PROGRESS.step("Asked Duo for other options", "duo")
        return True
    if "duo" in text.lower():
        trail.append(f"duo: {text[:120]}")
        if done["other"] and not done["sms"] and state.get("buttons"):
            return f"Duo offers no text passcode and asks for something else: {text[:160]}"
    return False


def _page_signature(page):
    return (
        page["href"].split("?")[0],
        tuple((i["type"], i["name"], i["id"]) for i in page["inputs"]),
        tuple(b["text"] for b in page["buttons"]),
        page["text"][:200],
    )


def _dump_shots(shots):
    """Only called when a login fails: the pictures are the fastest way to see why."""
    try:
        SHOTS.mkdir(parents=True, exist_ok=True)
        for old in SHOTS.glob("login-*.png"):
            old.unlink()
        for i, data in enumerate(shots, 1):
            (SHOTS / f"login-{i}.png").write_bytes(base64.b64decode(data))
        return str(SHOTS)
    except Exception as e:  # noqa: BLE001
        log(f"could not write login screenshots: {e}")
        return None


def login_site(start_url, username, password, done_origin, timeout_s=240):
    started = time.time()
    deadline = started + timeout_s
    trail, done, shots = [], {"username": 0, "password": 0, "sms": 0, "other": 0, "pick": 0, "trust": 0, "resubmit": 0}, []

    def failure(error, page=None):
        where = _dump_shots(shots[:8])
        log(f"login to {origin_of(start_url)} failed: {error}")
        for line in trail:
            debug(f"  {line}")
        PROGRESS.step(f"Failed: {error}")
        PROGRESS.finish(False, error)
        out = {"ok": False, "error": error, "log": trail}
        if page:
            out["url"] = page["href"]
        if where:
            out["screenshots"] = where
        return out

    PASSCODE.open()
    PROGRESS.start(start_url)
    PROGRESS.step(f"Opening {where(start_url)}")
    try:
        with tab(url="about:blank", background=False) as session:
            cdp("Page.enable", session_id=session)
            cdp("Page.navigate", url=start_url, session_id=session)
            last_signature, last_action_at, last_shot_at = None, time.time(), 0.0
            left_done_origin, prev_href = False, None

            while time.time() < deadline:
                time.sleep(0.7)
                if time.time() - last_shot_at >= LIVE_SHOT_EVERY_S:
                    live_shot(session)
                    last_shot_at = time.time()
                try:
                    page = js(session, _INSPECT_JS)
                except Exception as e:  # noqa: BLE001  (navigating; try again next tick)
                    trail.append(f"inspect: {e}")
                    continue
                if not page:
                    continue

                landed = login_landed(page, start_url, done_origin, left_done_origin, prev_href)
                left_done_origin = left_done_origin or page["origin"] != done_origin
                prev_href = page["href"]
                if landed:
                    trail.append(f"landed on {page['href']}")
                    live_shot(session)
                    clear_origin_tabs()  # warm tabs belong to the previous session
                    save_cookies()
                    PROGRESS.step(f"Signed in, on {where(page['href'])}")
                    PROGRESS.finish(True)
                    return {"ok": True, "url": page["href"], "log": trail, "elapsed_s": round(time.time() - started, 1)}

                code = PASSCODE.take() if done["sms"] else None
                if code:
                    duo = duo_session(page)
                    try:
                        enter_passcode(session if duo in (None, False) else duo, code, trail)
                    except Exception as e:  # noqa: BLE001
                        trail.append(f"passcode not entered: {e}")
                    last_action_at = time.time()
                    continue

                signature = _page_signature(page)
                if signature == last_signature:
                    # Nothing changed since our last action. Nudge the form a couple of times,
                    # then just wait: this is what waiting on Hanz for the Duo passcode looks like.
                    stalled = time.time() - last_action_at > 5
                    if stalled and done["resubmit"] < 2 and (done["username"] or done["password"]) and page["inputs"] and "duosecurity" not in page["href"]:
                        done["resubmit"] += 1
                        last_action_at = time.time()
                        trail.append(f"resubmitted ({submit_form(session)})")
                    continue

                last_signature = signature
                PROGRESS.step(f"On {where(page['href'])}", "duo" if "duosecurity" in page["href"] else None)
                if len(shots) < 8:
                    try:
                        shots.append(cdp("Page.captureScreenshot", session_id=session, format="png", _response_timeout=10)["data"])
                    except Exception:  # noqa: BLE001
                        pass
                trail.append(f"{page['href'][:100]} inputs={[(i['type'], i['name'] or i['id']) for i in page['inputs']]} buttons={[b['text'] or b['id'] for b in page['buttons']][:6]}")

                try:
                    # Duo's passcode box is a text field; it must not get the username.
                    on_duo = "duosecurity" in page["href"]
                    acted = not on_duo and fill_credentials(session, page, username, password, done, trail)
                except Exception as e:  # noqa: BLE001  (an SSO auto-redirect moved the DOM under us)
                    trail.append(f"skipped: {e}")
                    last_action_at = time.time()
                    continue
                if not acted:
                    acted = handle_duo(session, page, done, trail, origin_of(start_url).split("//")[-1])
                if isinstance(acted, str):
                    return failure(acted, page)
                if acted:
                    last_action_at = time.time()
                    continue

                if LOGIN_ERROR_RE.search(page["text"]) and done["password"]:
                    trail.append(page["text"][:200])
                    return failure("the site rejected the credentials", page)

            if done["sms"]:
                return failure("timed out waiting for the Duo passcode")
            return failure("timed out waiting for the login to complete (an unexpected page)")
    except Exception as e:
        PROGRESS.finish(False, f"{type(e).__name__}: {e}"[:300])
        raise
    finally:
        PASSCODE.close()


# ---- jev-ultrafast browsing -------------------------------------------------------


def browse(url, goal, max_steps=None, screenshot=False):
    from jev_ultrafast import Agent  # imported lazily: only this route needs it

    max_steps = max_steps or MAX_STEPS_DEFAULT
    started = time.time()
    steps, last = [], None
    # The agent drives a background tab, which has no compositor surface: asking it for
    # per-step screenshots hangs captureScreenshot until the CDP call times out, and the
    # whole browse fails before its first step. Take the one final shot ourselves instead.
    with Agent(url, goal, screenshots=False) as agent:
        for state in agent.run():
            last = state
            recent = state["history"][-1] if state["history"] else {}
            steps.append({
                "action": recent.get("action"),
                "target": recent.get("target"),
                "text": recent.get("text"),
                "url": state["page"]["url"],
                "elapsed_ms": state["elapsed_ms"],
            })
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
        if screenshot:
            # A failed screenshot must not cost the page text the browse already got.
            try:
                session = agent.browser.session
                cdp("Page.bringToFront", session_id=session)
                shot = cdp("Page.captureScreenshot", session_id=session, _response_timeout=45, format="jpeg", quality=72)
                SHOTS.mkdir(parents=True, exist_ok=True)
                path = SHOTS / f"{int(started)}.jpg"
                path.write_bytes(base64.b64decode(shot["data"]))
                out["screenshot_path"] = str(path)
            except Exception as e:  # noqa: BLE001
                log(f"browse screenshot failed: {e}")
                out["screenshot_error"] = f"{type(e).__name__}: {e}"[:300]
        return out


# ---- routes -----------------------------------------------------------------------
# Each handler takes the parsed body and returns (status, payload). Required keys are
# declared once, so no route repeats the same validation and error plumbing.


def route_fetch(body):
    result = fetch_healing(body["url"], body.get("method", "GET"), body.get("body"), body.get("headers"), allow_relogin=not body.get("no_relogin"))
    return 200, result


def route_login(body):
    with LOCK:
        result = login_site(body["url"], body["username"], body["password"], body["done_origin"], int(body.get("timeout_s") or 240))
    return (200 if result.get("ok") else 502), result


def route_login_code(body):
    code = passcode_of(str(body["code"]))
    if not code:
        return 400, {"error": "a Duo passcode is 4 to 10 digits"}
    if not PASSCODE.put(code):
        return 409, {"error": "no login is waiting for a passcode"}
    return 200, {"ok": True}


def route_session(body):
    """The board's "check": fetch the login URL without logging in. A live session goes
    straight through it to the site; a dead one is bounced to the identity provider."""
    url = body["url"]
    if not is_safe_http_url(url):
        return 400, {"error": "url must be HTTP(S)"}
    if LOCK.locked():
        return 409, {"error": "the browser is busy (a login or fetch is running)"}
    try:
        result = fetch_healing(url, allow_relogin=False)
    except SessionExpired as e:
        return 200, {"ok": False, "reason": str(e)}
    return 200, {"ok": not needs_login(result, url), "url": result.get("url")}


def route_browse(body):
    """Browse, and if the site bounced us to its identity provider, log in and browse again.
    The re-login calls /login back here, so LOCK must be released while it runs."""
    url = body["url"]
    args = (url, body["goal"], body.get("max_steps"), bool(body.get("screenshot")))
    with LOCK:
        result = browse(*args)
    if not browse_hit_login(result["url"], result["text"], url):
        return 200, result
    host = origin_of(url).split("//")[-1]
    log(f"browse of {host} landed on a sign-in page, re-logging in")
    if not ask_daemon_relogin(host, wait=True):
        return 200, result
    with LOCK:
        return 200, browse(*args)


def route_screenshot(body):
    with LOCK:
        return 200, capture_screenshot(body["url"], bool(body.get("full_page")), body.get("selector"))


def route_cookies_save(_body):
    with LOCK:
        return 200, {"saved": save_cookies()}


def route_cookies_restore(_body):
    with LOCK:
        return 200, {"restored": restore_cookies()}


ROUTES = {
    "/fetch": (route_fetch, ("url",)),
    "/login": (route_login, ("url", "username", "password", "done_origin")),
    "/login/code": (route_login_code, ("code",)),
    "/session": (route_session, ("url",)),
    "/browse": (route_browse, ("url", "goal")),
    "/screenshot": (route_screenshot, ("url",)),
    "/cookies/save": (route_cookies_save, ()),
    "/cookies/restore": (route_cookies_restore, ()),
}


class Handler(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        debug(f"{self.command} {self.path} -> {args[1] if len(args) > 1 else ''}")

    def _json(self, code, payload):
        data = json.dumps(payload).encode()
        self.send_response(code)
        self.send_header("content-type", "application/json")
        self.send_header("content-length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path == "/health":
            return self._json(200, {"ok": True, "busy": LOCK.locked(), "cookie_file": COOKIE_FILE.exists()})
        if self.path == "/login/status":
            return self._json(200, {"login": PROGRESS.snapshot()})
        if self.path == "/login/shot":
            shot = PROGRESS.image()
            if not shot:
                return self._json(404, {"error": "no picture yet"})
            data = base64.b64decode(shot)
            self.send_response(200)
            self.send_header("content-type", "image/jpeg")
            self.send_header("content-length", str(len(data)))
            self.send_header("cache-control", "no-store")
            self.end_headers()
            self.wfile.write(data)
            return
        self._json(404, {"error": "not found"})

    def do_POST(self):
        route = ROUTES.get(self.path)
        if not route:
            return self._json(404, {"error": "not found"})
        handler, required = route
        try:
            length = int(self.headers.get("content-length") or 0)
            body = json.loads(self.rfile.read(length) or b"{}")
        except ValueError:
            return self._json(400, {"error": "body must be JSON"})
        missing = [k for k in required if not body.get(k)]
        if missing:
            return self._json(400, {"error": f"{', '.join(missing)} required"})
        try:
            code, payload = handler(body)
            return self._json(code, payload)
        except SessionExpired as e:
            return self._json(502, {"error": f"not logged in: {e}"})
        except Exception as e:  # noqa: BLE001
            traceback.print_exc()
            return self._json(500, {"error": f"{type(e).__name__}: {e}"[:500]})


def main():
    port = int(os.environ.get("NEOPOKE_BROWSER_PORT", "7332"))
    # Snapshot previous process's tabs BEFORE any own() call (restore_cookies opens a tab).
    prior_tabs = owned_before()
    for what, fn in (
        ("tab sweep", lambda: sweep_our_tabs(startup=True, before=prior_tabs)),
        ("cookie restore", restore_cookies),
    ):
        try:
            n = fn()
            if n:
                log(f"{what}: {n}")
        except Exception as e:  # noqa: BLE001
            log(f"{what} skipped: {e}")
    threading.Thread(target=cookie_saver, daemon=True).start()
    if KEEPALIVE_URLS:
        threading.Thread(target=keepalive, daemon=True).start()
    log(f"sidecar on http://127.0.0.1:{port}; keepalive {KEEPALIVE_EVERY_S}s x{len(KEEPALIVE_URLS)}; verbose={VERBOSE}")
    ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()


if __name__ == "__main__":
    main()
