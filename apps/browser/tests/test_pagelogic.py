import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from neopoke_browser.pagelogic import (  # noqa: E402
    is_idempotent, is_safe_http_url, needs_login, origin_of, username_for_page, wants_push,
)

D2L = "https://learn.uwaterloo.ca/d2l/api/lp/1.63/users/whoami"


class TestPageLogic(unittest.TestCase):
    def test_origin_of(self):
        self.assertEqual(origin_of(D2L), "https://learn.uwaterloo.ca")
        self.assertEqual(origin_of("not a url"), "")

    def test_safe_url(self):
        self.assertTrue(is_safe_http_url("https://x.dev/a"))
        self.assertFalse(is_safe_http_url("file:///etc/passwd"))
        self.assertFalse(is_safe_http_url("https://user:pw@x.dev"))

    def test_needs_login_on_auth_status(self):
        self.assertTrue(needs_login({"status": 403, "url": D2L}, D2L))
        self.assertTrue(needs_login({"status": 401, "url": D2L}, D2L))

    def test_needs_login_when_a_200_is_really_the_sso_page(self):
        # fetch() follows redirects, so a dead session answers 200 from the identity provider.
        r = {"status": 200, "url": "https://adfs.uwaterloo.ca/adfs/ls/?SAMLRequest=x"}
        self.assertTrue(needs_login(r, D2L))

    def test_same_origin_login_page_still_needs_login(self):
        schedule = "https://uwaterloo.ca/final-examination-schedule/?check_logged_in=1"
        redirected = "https://uwaterloo.ca/final-examination-schedule/user/login?destination=x"
        self.assertTrue(needs_login({"status": 200, "url": redirected}, schedule))

    def test_healthy_response_is_not_a_login(self):
        self.assertFalse(needs_login({"status": 200, "url": D2L}, D2L))
        self.assertFalse(needs_login({"status": 404, "url": D2L}, D2L))
        # a same-origin redirect is fine
        self.assertFalse(needs_login({"status": 200, "url": "https://learn.uwaterloo.ca/d2l/home"}, D2L))

    def test_only_idempotent_methods_are_replayed(self):
        self.assertTrue(is_idempotent("GET"))
        self.assertTrue(is_idempotent(None))
        self.assertFalse(is_idempotent("POST"))

    def test_username_gets_the_domain_the_page_asks_for(self):
        self.assertEqual(username_for_page("hnqpo", "Sign in with username@uwaterloo.ca"), "hnqpo@uwaterloo.ca")
        self.assertEqual(username_for_page("hnqpo", "Enter your user id"), "hnqpo")
        self.assertEqual(username_for_page("a@b.ca", "Sign in with username@uwaterloo.ca"), "a@b.ca")

    def test_push_offer_vs_push_already_sent(self):
        self.assertTrue(wants_push("choose an authentication method: send me a push"))
        self.assertFalse(wants_push("we pushed a login request to your device"))
        self.assertFalse(wants_push("enter your password"))


if __name__ == "__main__":
    unittest.main()
