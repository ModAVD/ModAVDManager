"""Offline preflight checks. Never run a real CLI, emulator or adb."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import test_regional_guest as regional
import test_resolution_guest as guest


class ResolutionIsolationTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        emulator = self.root / "sdk/emulator/emulator.exe"
        emulator.parent.mkdir(parents=True)
        emulator.touch()
        self.out = self.root / "reports/display.json"
        self.args = [guest.__file__, "--root", str(self.root), "--legacy-cli", str(self.root / "old.exe"),
                     "--out", str(self.out)]
        self.plan = dict(portBase=34000, adbServerPort=34098, scriptAdbServerPort=34099)

    def write(self, meta):
        (self.root / "mas-avd.json").write_text(json.dumps(meta), encoding="utf-8")

    def rejected(self, meta):
        self.write(meta)
        with patch.object(sys, "argv", self.args), patch.object(
            guest.subprocess, "run", side_effect=AssertionError("unexpected CLI call")
        ) as run:
            with self.assertRaises(SystemExit):
                guest.main()
            run.assert_not_called()
        self.assertFalse(self.out.parent.exists())

    def test_requires_explicit_opt_out(self):
        self.rejected(self.plan)
        for value in (True, None, "false", 0):
            with self.subTest(value=value):
                self.rejected(dict(self.plan, shareDefaultAdbServer=value))

    def test_rejects_default_fallback_and_colliding_ports(self):
        for key, value in (("portBase", "20000"), ("portBase", 5500), ("portBase", 49100),
                           ("adbServerPort", 20049), ("scriptAdbServerPort", 20050),
                           ("adbServerPort", 5037), ("scriptAdbServerPort", 34098),
                           ("adbServerPort", 34021), ("scriptAdbServerPort", None)):
            with self.subTest(key=key, value=value):
                self.rejected(dict(self.plan, shareDefaultAdbServer=False, **{key: value}))

    def test_fresh_private_root_reaches_cli(self):
        self.write(dict(self.plan, shareDefaultAdbServer=False))
        with patch.object(sys, "argv", self.args), patch.object(
            guest.subprocess, "run", side_effect=RuntimeError("stub")
        ) as run:
            with self.assertRaisesRegex(RuntimeError, "stub"):
                guest.main()
        self.assertEqual([call.args[0][4] for call in run.call_args_list], ["create", "stop"])

    def test_optimized_python_cannot_skip_checks(self):
        self.write(dict(self.plan, shareDefaultAdbServer=False))
        (self.root / "avd/mas_0.avd").mkdir(parents=True)
        for flag in ("-O", "-OO"):
            with self.subTest(flag=flag):
                run = subprocess.run([sys.executable, "-B", "-I", "-X", "utf8", flag, *self.args],
                                     capture_output=True, encoding="utf-8", timeout=15)
                self.assertNotEqual(run.returncode, 0)
                self.assertIn("without -O", run.stderr)
                self.assertFalse(self.out.parent.exists())


class RegionalIsolationTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        checkout = Path(temp.name)
        self.script = checkout / "scripts/test_regional_guest.py"
        self.script.parent.mkdir()
        self.script.write_bytes(Path(regional.__file__).read_bytes())
        self.root = checkout / "out/guest"
        sdk = self.root / "sdk/emulator"
        sdk.mkdir(parents=True)
        (sdk / "emulator.exe").touch()
        plan = dict(portBase=34100, adbServerPort=34198, scriptAdbServerPort=34199, shareDefaultAdbServer=False)
        (self.root / "mas-avd.json").write_text(json.dumps(plan), encoding="utf-8")
        old = checkout / "old.exe"
        old.touch()
        self.args = [str(self.script), "--root", str(self.root), "--legacy-cli", str(old),
                     "--lock", str(checkout / "lock"), "--go", str(checkout / "unused-go.exe")]

    def test_optimized_python_stops_before_build(self):
        (self.root / "avd/mas_0.avd").mkdir(parents=True)
        for flag in ("-O", "-OO"):
            with self.subTest(flag=flag):
                run = subprocess.run([sys.executable, "-B", "-I", "-X", "utf8", flag, *self.args],
                                     capture_output=True, encoding="utf-8", timeout=15)
                self.assertNotEqual(run.returncode, 0)
                self.assertFalse((self.root / "tools").exists())
                self.assertFalse((self.root.parent / "regional-env").exists())
                self.assertIn("without -O", run.stderr)

    def test_private_root_reaches_build_and_test(self):
        with (patch.object(regional, "__file__", str(self.script)), patch.object(sys, "argv", self.args),
              patch.object(regional.subprocess, "run") as run):
            regional.main()
        self.assertEqual([call.args[0][1] for call in run.call_args_list], ["build", "test"])


if __name__ == "__main__":
    unittest.main()
