"""Pure helpers for the sidecar: no Chrome, no network, no third-party imports.

Kept separate so they can be unit-tested in CI without a browser.
"""

import re
import threading
from urllib.parse import urlsplit

AUTH_STATUSES = (401, 403)
LOGIN_PATH_RE = re.compile(r"/(?:user/)?(?:log-?in|signin)(?:/|$)", re.I)


def origin_of(url: str) -> str:
    p = urlsplit(url)
    return f"{p.scheme}://{p.netloc}" if p.scheme and p.netloc else ""


def is_safe_http_url(url: str) -> bool:
    """HTTP(S), has a host, and carries no embedded credentials."""
    p = urlsplit(url)
    return p.scheme in ("http", "https") and bool(p.netloc) and not p.username and not p.password


def needs_login(result: dict, requested_url: str) -> bool:
    """True when a fetch result means 'the session is gone', not 'the server said no'.

    Two shapes: an explicit 401/403, or a 200 that is really the identity provider's
    login page because fetch() silently followed a cross-origin redirect. The second
    one is why a dead D2L session used to look healthy.
    """
    if result.get("status") in AUTH_STATUSES:
        return True
    final = result.get("url") or ""
    want = origin_of(requested_url)
    if final and LOGIN_PATH_RE.search(urlsplit(final).path):
        return True
    return bool(final and want and origin_of(final) != want)


SIGN_IN_RE = re.compile(r"sign ?in|log ?in|username|password", re.I)


def browse_hit_login(final_url: str, page_text: str, start_url: str) -> bool:
    """A browse that started on one site and ended on another site's sign-in page was bounced
    to the identity provider. Leaving the site is not enough on its own: following a link
    off-site is a normal browse."""
    return needs_login({"url": final_url}, start_url) and bool(SIGN_IN_RE.search(page_text[:2000]))


def login_landed(page: dict, start_url: str, done_origin: str, left_done_origin: bool, prev_href: str | None) -> bool:
    """Has a scripted login finished? Being on done_origin is not enough when the login also
    starts there (D2L's /d2l/login, a Drupal saml_login): the first look can land before the
    redirect to the identity provider, and calling that a success leaves the session dead.
    So a login that never left the site only counts once it has moved off the start URL to a
    page with no login form, and stayed there for two looks in a row."""
    if page.get("origin") != done_origin:
        return False
    if left_done_origin:
        return True
    href = page.get("href") or ""
    return href != start_url and not page.get("inputs") and href == prev_href


def is_idempotent(method: str) -> bool:
    """Only these may be replayed after a re-login; replaying a POST could double-submit."""
    return (method or "GET").upper() in ("GET", "HEAD", "OPTIONS")


def username_for_page(username: str, page_text: str) -> str:
    """Some identity providers insist on user@domain ('Sign in with username@uwaterloo.ca').
    Take the domain from the page's own hint rather than hardcoding it."""
    if "@" in username:
        return username
    m = re.search(r"(?:username|user ?id|user)@([a-z0-9.-]+\.[a-z]{2,})", page_text, re.I)
    return f"{username}@{m.group(1)}" if m else username


LOGIN_ERROR_RE = re.compile(r"incorrect user id or password|incorrect password|invalid credentials|access denied|not recognized", re.I)
TRUST_PROMPT_RE = re.compile(r"yes,? this is my device|trust (this )?browser", re.I)


def passcode_of(text: str) -> str:
    """The digits of a Duo passcode as Hanz typed it ("123 456" too); "" if it is not one."""
    code = re.sub(r"[\s-]", "", text)
    return code if code.isdigit() and 4 <= len(code) <= 10 else ""


class PasscodeSlot:
    """The Duo passcode Hanz sends to neo, handed from /login/code to the running login.
    /login holds LOCK for the whole login, so this has its own."""

    def __init__(self):
        self._lock = threading.Lock()
        self._code = None
        self.waiting = False

    def open(self):
        with self._lock:
            self._code, self.waiting = None, True

    def close(self):
        with self._lock:
            self._code, self.waiting = None, False

    def put(self, code):
        with self._lock:
            if not self.waiting:
                return False
            self._code = code
            return True

    def take(self):
        with self._lock:
            code, self._code = self._code, None
            return code
