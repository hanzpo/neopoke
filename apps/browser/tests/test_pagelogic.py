import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from neopoke_browser.pagelogic import (  # noqa: E402
    browse_hit_login, is_idempotent, is_safe_http_url, login_landed, needs_login, origin_of, username_for_page, passcode_of, PasscodeSlot, LoginProgress,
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

    def test_passcode_of(self):
        self.assertEqual(passcode_of(" 123 456 "), "123456")
        self.assertEqual(passcode_of("123-456"), "123456")
        self.assertEqual(passcode_of("12"), "")
        self.assertEqual(passcode_of("abc123"), "")

    def test_passcode_only_reaches_a_login_that_waits_for_one(self):
        slot = PasscodeSlot()
        self.assertFalse(slot.put("123456"))
        slot.open()
        self.assertTrue(slot.put("123456"))
        self.assertEqual(slot.take(), "123456")
        self.assertIsNone(slot.take())
        slot.put("654321")
        slot.close()
        self.assertIsNone(slot.take())
        self.assertFalse(slot.put("111111"))

    def test_browse_bounced_to_sso_vs_followed_a_link(self):
        start = "https://uwaterloo.ca/final-examination-schedule/"
        adfs = "https://adfs.uwaterloo.ca/adfs/ls/?SAMLRequest=x"
        self.assertTrue(browse_hit_login(adfs, "Sign in with username@uwaterloo.ca Next", start))
        self.assertFalse(browse_hit_login("https://registrar.uwaterloo.ca/exams", "Exam rules", start))
        self.assertFalse(browse_hit_login(start + "?term=1269", "Sign in", start))

    def test_login_does_not_finish_on_its_own_start_page(self):
        start = "https://learn.uwaterloo.ca/d2l/login?target=%2fd2l%2fhome"
        done = "https://learn.uwaterloo.ca"
        on_start = {"origin": done, "href": start, "inputs": []}
        self.assertFalse(login_landed(on_start, start, done, False, None))
        self.assertFalse(login_landed(on_start, start, done, False, start))
        # Same-origin hop before the IdP redirect: not done on first sight.
        hop = {"origin": done, "href": done + "/d2l/lp/auth/saml/initiate-login", "inputs": []}
        self.assertFalse(login_landed(hop, start, done, False, start))
        # Already signed in: settles on home with no form.
        home = {"origin": done, "href": done + "/d2l/home", "inputs": []}
        self.assertTrue(login_landed(home, start, done, False, home["href"]))
        form = {"origin": done, "href": done + "/d2l/lp/auth/login", "inputs": [{"type": "password"}]}
        self.assertFalse(login_landed(form, start, done, False, form["href"]))
        # Back from the identity provider: done at once.
        self.assertTrue(login_landed(home, start, done, True, None))
        self.assertFalse(login_landed({"origin": "https://adfs.uwaterloo.ca", "href": "x", "inputs": []}, start, done, True, None))


    def test_login_progress(self):
        t = [100.0]
        p = LoginProgress(clock=lambda: t[0])
        self.assertIsNone(p.snapshot())
        p.step("ignored before a login starts")
        p.start("https://learn.example/login")
        p.step("On learn.example/login", "signing_in")
        p.step("On learn.example/login")
        t[0] = 103.0
        p.step("Duo texted Hanz a passcode", "code")
        p.shot("abc")
        s = p.snapshot()
        self.assertEqual(s["phase"], "code")
        self.assertEqual([x["text"] for x in s["steps"]], ["On learn.example/login", "Duo texted Hanz a passcode"])
        self.assertEqual((s["shot_at"], p.image()), (103.0, "abc"))
        s["steps"].append("mutating the copy")
        self.assertEqual(len(p.snapshot()["steps"]), 2)
        p.finish(False, "timed out")
        s = p.snapshot()
        self.assertEqual((s["running"], s["ok"], s["phase"], s["error"]), (False, False, "failed", "timed out"))
        for i in range(60):
            p.step(f"step {i}")
        self.assertEqual(len(p.snapshot()["steps"]), LoginProgress.MAX_STEPS)
        p.start("https://other.example/login")
        self.assertIsNone(p.image())


if __name__ == "__main__":
    unittest.main()
