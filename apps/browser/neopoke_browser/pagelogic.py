"""Pure helpers for the sidecar: no Chrome, no network, no third-party imports.

Kept separate so they can be unit-tested in CI without a browser.
"""

import re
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
PUSH_OFFER_RE = re.compile(r"send me a push|duo push|other options|choose an authentication", re.I)
PUSH_SENT_RE = re.compile(r"pushed a login request|check your (phone|device)|sent .*push|waiting for", re.I)


def wants_push(page_text: str) -> bool:
    """Duo is offering a push and has not already sent one."""
    return bool(PUSH_OFFER_RE.search(page_text)) and not PUSH_SENT_RE.search(page_text)
