import contextlib
import io
import unittest

from check_tests import check, fingerprint


def event(action, test="", output="", kind=""):
    return dict(Action=action, Package="pkg", Test=test, Output=output, OutputType=kind)


class TestGate(unittest.TestCase):
    def setUp(self):
        self.known = {("pkg", "TestA/case"): fingerprint("got X\nwant Y\n")}
        self.start = [event("start"), event("pass", "TestB")]
        self.diff = [
            event("output", "TestA/case", "    file_test.go:47: got X\n", "error"),
            event("output", "TestA/case", "want Y\n", "error-continue"),
        ]
        self.end = [event("fail", name) for name in ("TestA/case", "TestA", "")]
        self.log = io.StringIO()
        self.enterContext(contextlib.redirect_stdout(self.log))

    def test_reviewed_failure(self):
        self.assertEqual(check(self.start + self.diff + self.end, self.known), ([], True))
        self.assertIn("::warning::", self.log.getvalue())

    def test_fixed_case(self):
        events = self.start + [event("pass", name) for name in ("TestA/case", "TestA", "")]
        self.assertEqual(check(events, self.known), ([], False))
        self.assertIn("::notice::", self.log.getvalue())

    def test_regressions(self):
        for name, extra in {
            "changed diagnostic": [event("output", "TestA/case", "extra", "error")],
            "sibling": [event("fail", "TestA/other")],
            "parent": [event("output", "TestA", "extra", "error")],
            "build failure": [dict(Action="build-fail", ImportPath="other")],
            "panic": [event("output", "TestA/case", "panic: crashed")],
        }.items():
            with self.subTest(name=name):
                self.assertTrue(check(self.start + self.diff + extra + self.end, self.known)[0])

    def test_incomplete_run(self):
        for end in ([], [event("pass")], [event("skip", "TestA/case"), event("pass")]):
            with self.subTest(end=end):
                self.assertTrue(check(self.start + end, self.known)[0])
