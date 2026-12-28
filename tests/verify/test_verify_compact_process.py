"""Offline checks for the compact process verifier. No Go toolchain or SDK needed."""
from pathlib import Path
from subprocess import CompletedProcess, TimeoutExpired
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import verify_compact_process as verify


class CompactProcessTest(unittest.TestCase):
    def test_positive_needs_both_stages(self):
        test = "TestCompactBudgetShortDeadline"
        output = (f"--- PASS: {test} (6.00s)\n"
                  f"    --- PASS: {test}/convert (3.00s)\n"
                  f"    --- PASS: {test}/compare (3.00s)\n")
        self.assertTrue(verify.expected_result(CompletedProcess([], 0, output), test, False))
        for bad in ("ok [no tests to run]", output.splitlines()[0], output.replace("/compare", "/other"),
                    output.replace("PASS", "SKIP"), output + output):
            with self.subTest(output=bad):
                self.assertFalse(verify.expected_result(CompletedProcess([], 0, bad), test, False))

    def test_overflow_needs_the_named_assertion_and_subtest(self):
        test = "TestCompactTimeout"
        output = ("    compact_policy_test.go:63: got 30m0s want 2562047h47m16.854775807s\n"
                  "--- FAIL: TestCompactTimeout (0.00s)\n"
                  "    --- FAIL: TestCompactTimeout/saturate (0.00s)\n")
        self.assertTrue(verify.expected_result(CompletedProcess([], 1, output), test, True))
        self.assertFalse(verify.expected_result(CompletedProcess([], 2, output), test, True))
        for bad in (output.replace("saturate", "other"), output.replace(test, test + "Text"),
                    output.replace("30m0s", "other"), output + "--- FAIL: Other (0.01s)\n",
                    output + "FAIL package [build failed]", output + "panic: test timed out"):
            with self.subTest(output=bad):
                self.assertFalse(verify.expected_result(CompletedProcess([], 1, bad), test, True))

    def test_threshold_requires_passing_siblings(self):
        test = "TestCompactBudgetThresholdPipeline"
        output = (f"    Skipped:false\n--- FAIL: {test} (0.10s)\n"
                  f"    --- FAIL: {test}/-512 (0.01s)\n"
                  f"    --- PASS: {test}/0 (0.01s)\n"
                  f"    --- PASS: {test}/512 (0.01s)\n")
        self.assertTrue(verify.expected_result(CompletedProcess([], 1, output), test, True))
        for status in ("FAIL", "SKIP"):
            run = CompletedProcess([], 1, output.replace("PASS", status, 1))
            self.assertFalse(verify.expected_result(run, test, True))

    def test_bad_baseline_stops_before_overlay(self):
        with tempfile.TemporaryDirectory() as out:
            args = ["verify_compact_process.py", "--out", out, "--case", "overflow"]
            with patch.object(sys, "argv", args), patch.object(verify.subprocess, "run") as run:
                run.return_value = CompletedProcess([], 0, "--- PASS: TestCompactTimeout (0.00s)\n")
                with self.assertRaisesRegex(RuntimeError, "overflow-baseline"):
                    verify.main()
                run.assert_called_once()
                command = run.call_args.args[0]
                self.assertEqual(command[-1], "./internal/emu/disk")
                self.assertIn("-run=^TestCompactTimeout$/^saturate$", command)
                self.assertFalse(any(arg.startswith("-overlay=") for arg in command))

    def test_timeout_keeps_partial_output(self):
        with tempfile.TemporaryDirectory() as out:
            args = ["verify_compact_process.py", "--out", out, "--case", "scaled-deadline"]
            with patch.object(sys, "argv", args), patch.object(verify.subprocess, "run") as run:
                run.side_effect = TimeoutExpired("go test", 90, output=b"partial log\n")
                with self.assertRaisesRegex(RuntimeError, "scaled-deadline-baseline: .* timed out"):
                    verify.main()
                run.assert_called_once()
                self.assertEqual(run.call_args.args[0][-1], "./internal/emu")
                self.assertEqual(run.call_args.kwargs["timeout"], 90)
                log = Path(out) / "scaled-deadline-baseline.log"
                self.assertEqual(log.read_text("utf-8"), "partial log\n")


if __name__ == "__main__":
    unittest.main()
