"""Offline release checks. Tags and assets exist only in the temporary fixture."""
import hashlib
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("component-release.ps1").resolve()


@unittest.skipUnless(shutil.which("pwsh") and shutil.which("git"), "PowerShell 7 and Git required")
class ComponentReleaseTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.git("init", "--quiet")
        (self.root / "internal/buildinfo").mkdir(parents=True)
        (self.root / "internal/buildinfo/buildinfo.go").write_text('var Version = "1.0.0"\n', encoding="utf-8")
        (self.root / "changelog.d").mkdir()
        self.fragment("old.feat.md", "旧", "Old")
        self.git("add", ".")
        self.commit("Old release")
        self.git("tag", "v0.54.1")
        self.git("tag", "upstream-v99.0.0")
        self.git("tag", "v9.0.0-beta")
        (self.root / "artifacts").mkdir()
        (self.root / "artifacts/ModAVDManager-1.0.0-win-x64.zip").write_bytes(b"synthetic ZIP fixture")

    def git(self, *args):
        return subprocess.check_output(["git", *args], cwd=self.root, encoding="utf-8").strip()

    def commit(self, msg):
        self.git("-c", "user.name=Release Fixture", "-c", "user.email=fixture@example.invalid",
                 "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", msg)

    def fragment(self, name, zh, en):
        (self.root / "changelog.d" / name).write_text(f"{zh}\n{en}\n", encoding="utf-8")

    def run_script(self, version="1.0.0", ref="refs/heads/main", mode="Validate", sha=None):
        return subprocess.run(
            ["pwsh", "-NoProfile", "-File", str(SCRIPT), "-Version", version, "-Mode", mode,
             "-SourceSHA", sha or self.git("rev-parse", "HEAD"), "-SourceRef", ref,
             "-Notes", "notes.md", "-Assets", "artifacts"],
            cwd=self.root, capture_output=True, encoding="utf-8", errors="replace", timeout=20,
        )

    def assert_result(self, result, error=""):
        if error:
            self.assertNotEqual(result.returncode, 0)
            self.assertIn(error, result.stderr)
        else:
            self.assertEqual(result.returncode, 0, result.stderr)

    def test_validate_dispatch_identity_and_numeric_tags(self):
        self.assert_result(self.run_script())
        self.assert_result(self.run_script(version="v1.0.0"), "three numeric parts")
        self.assert_result(self.run_script(ref="refs/heads/test"), "dispatch this workflow on main")
        self.assert_result(self.run_script(sha="0" * 40), "checkout does not match")
        self.assert_result(self.run_script(version="1.0.1"), "buildinfo.Version must match")
        self.git("tag", "v1.2.0")
        self.assert_result(self.run_script(), "must be greater than v1.2.0")
        self.git("tag", "v1.0.0")
        self.assert_result(self.run_script(), "tag already exists")

    def test_notes_only_new_files_and_checksum_is_lf(self):
        self.fragment("old.feat.md", "被编辑的旧说明", "Edited old note")
        self.fragment("added.feat.md", "新功能", "New feature")
        self.fragment("fixed.fix.md", "修复了问题", "Fixed an issue")
        self.git("add", "changelog.d")
        self.commit("New release")
        self.assert_result(self.run_script(mode="Notes"))
        self.assertEqual((self.root / "notes.md").read_bytes(),
                         "## 新增\n\n- 新功能\n\n## 修复\n\n- 修复了问题\n\n## Added\n\n- New feature\n\n## Fixed\n\n- Fixed an issue\n".encode())
        expected = hashlib.sha256(b"synthetic ZIP fixture").hexdigest()
        self.assertEqual((self.root / "artifacts/SHA256SUMS.txt").read_bytes(),
                         f"{expected}  ModAVDManager-1.0.0-win-x64.zip\n".encode())

    def test_empty_notes_and_unexpected_artifact(self):
        self.assert_result(self.run_script(mode="Notes"))
        self.assertEqual((self.root / "notes.md").read_text(encoding="utf-8"),
                         "无用户可见改动 / No user-visible changes\n")
        self.assert_result(self.run_script(mode="Notes"), "unexpected manager release artifact contents")


if __name__ == "__main__":
    unittest.main()
