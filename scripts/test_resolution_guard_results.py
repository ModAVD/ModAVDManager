"""Offline checks of verbose go test output. No Go toolchain required."""
from pathlib import Path
import subprocess
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import test_resolution_guards as guards


def caught(variant, messages, extra="", code=1):
    test = next(row[3] for row in guards.CASES if row[0] == variant)
    output = f"=== RUN   {test}\n"
    for suffix, message in messages:
        if suffix:
            output += f"=== RUN   {test}{suffix}\n"
        output += f"    {message}\n"
    output += f"--- FAIL: {test} (0.01s)\n"
    for suffix in dict(messages):
        if suffix:
            output += f"    --- FAIL: {test}{suffix} (0.01s)\n"
    run = subprocess.CompletedProcess([], code, output + extra + "FAIL\n")
    with patch.object(subprocess, "run", return_value=run):
        return guards.caught(variant, test, *guards.run_tests("go", "unused", [test]))


class GuardResultsTest(unittest.TestCase):
    def test_unrelated_failure(self):
        self.assertEqual(set(guards.FAILURES), {row[0] for row in guards.CASES})
        for variant in guards.FAILURES:
            with self.subTest(variant=variant):
                self.assertFalse(caught(variant, [("", "fixture_test.go:52: cannot create temporary directory")]))

    def test_same_message_in_different_subtests(self):
        both = [("/0/portrait=" + p, "resolution_test.go:75: resolution = 720") for p in ("true", "false")]
        self.assertTrue(caught("new default", both))
        self.assertFalse(caught("new default", both[:1]))
        self.assertFalse(caught("pre-boot preset", both))
        self.assertFalse(caught("new default", both, "panic: timeout\n"))
        self.assertFalse(caught("new default", both, "--- FAIL: TestOther (0.01s)\n"))
        self.assertFalse(caught("new default", both, "exit status 2\n"))
        self.assertFalse(caught("new default", both, "go: failed to trim cache: access denied\n"))
        self.assertFalse(caught("new default", both, code=2))

    def test_unordered_orientation_checks(self):
        cfg = r"hw.lcd.width=720\nhw.lcd.height=1280\n"
        messages = [("", f'resolution_test.go:200: "{prefix}{cfg}": landscape')
                    for prefix in ("", r"hw.initialOrientation=natural\n")]
        self.assertTrue(caught("orientation fallback", messages[::-1]))
        self.assertFalse(caught("orientation fallback", messages[:1] * 2))

    def test_first_update_request(self):
        message = "http_test.go:248: update requests [{DeviceNames:{SoCModel:<nil>} Resolution:%s} {Resolution:<nil>}]"
        self.assertTrue(caught("HTTP update wiring", [("", message % "<nil>")]))
        self.assertFalse(caught("HTTP update wiring", [("", message % "0x1234")]))
        self.assertFalse(caught("HTTP create wiring", [("", message % "<nil>")]))

    def test_cli_update_needs_the_empty_request_error(self):
        prefix = "args_test.go:399: resolution alone: {Resolution:<nil>} "
        self.assertTrue(caught("CLI update wiring", [("", prefix + "没有要改的内容：至少给 --resolution 中的一个")]))
        self.assertFalse(caught("CLI update wiring", [("", prefix + "cannot create temporary directory")]))


if __name__ == "__main__":
    unittest.main()
