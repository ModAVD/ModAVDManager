"""Offline release contract. Every synthetic Git ref, artifact and release belongs to the temporary fixture."""
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch
import zipfile

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import ci_scope
import component_release as r
from prepare_component_version import prepare


def sha(b):
    return hashlib.sha256(b).hexdigest()


def official(tag, **extra):
    return dict(tag_name=tag, **({"draft": False, "prerelease": False} | extra))


@contextmanager
def cwd(path):
    old = Path.cwd()
    os.chdir(path)
    try:
        yield
    finally:
        os.chdir(old)


class ReleaseTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = Path(tmp.name)
        self.repo = self.tmp / "manager"
        self.repo.mkdir()
        self.git("init", "--quiet", "-b", "main")
        self.git("config", "core.autocrlf", "false")
        self.git("config", "user.name", "Release Fixture")
        self.git("config", "user.email", "fixture@example.invalid")
        self.git("config", "commit.gpgsign", "false")
        self.git("config", "tag.gpgsign", "false")
        self.file("go.mod", "module modavd\n\ntoolchain go1.26.5\n")
        self.file("scripts/macos-builder.sha", "b" * 40 + "\n")
        self.file("changelog.d/old.fix.md", "旧条目\nAlready released\n")
        self.commit("published")
        self.first = self.git("rev-parse", "HEAD")
        self.git("tag", "v0.9.9")
        self.file("changelog.d/failed.feat.md", "失败版本保留\nChange from an unpublished tag\n")
        self.commit("unpublished")
        self.git("tag", "v0.10.0")
        self.file("changelog.d/final.fix.md", "本次修复\nNew fix\n")
        self.file("changelog.d/old.fix.md", "旧条目编辑\nEdited old fragment\n")
        self.commit("candidate")
        self.head = self.git("rev-parse", "HEAD")
        self.git("tag", "-a", "v1.0.0", "-m", "annotated fixture")
        self.git("tag", "v8.4.0-rc.1")
        self.git("update-ref", "refs/remotes/origin/main", self.head)
        self.releases = [official("v0.9.9"), official("v0.10.0", prerelease=True)]
        self.push = dict(repository=dict(full_name=r.REPO), ref="refs/tags/v1.0.0", created=True, forced=False,
                         deleted=False, before="0" * 40, after=self.git("rev-parse", "refs/tags/v1.0.0"))

    def git(self, *args):
        return r.git(self.repo, *args)

    def commit(self, msg):
        self.git("add", ".")
        self.git("commit", "--quiet", "-m", msg)

    def file(self, name, data):
        p = self.repo / name
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_bytes(data.encode() if isinstance(data, str) else data)
        return p

    def test_numeric_tag_ancestry_and_published_baseline(self):
        record = r.validate(self.repo, "v1.0.0", self.head, self.releases)
        self.assertEqual((record["previous"], record["previous_commit"]), ("v0.9.9", self.first))
        self.assertEqual(r.tag_event(self.repo, "push", self.push, self.push["ref"], self.head), ("v1.0.0", self.head))
        text = r.notes(self.repo, record["previous_commit"], self.head)
        for want in ("失败版本保留", "Change from an unpublished tag", "本次修复", "New fix", "## Fixed", "## 修复"):
            self.assertIn(want, text)
        self.assertNotIn("Edited old fragment", text)
        self.assertEqual(r.notes(self.repo, self.head, self.head), "无用户可见改动 / No user-visible changes")
        for tag in ("v1.0", "1.0.0", "v01.0.0", "v65536.0.0", "v0.65536.0", "v0.0.65536", "v1.0.0\n"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                r.parts(tag)
        self.assertEqual(r.parts("v65535.65535.65535"), (65535,) * 3)
        for bad in (official("v1.0.0"), official("v1.0.0", draft=True)):
            with self.assertRaisesRegex(ValueError, "already exists"):
                r.validate(self.repo, "v1.0.0", self.head, [bad])
        with self.assertRaisesRegex(ValueError, "checkout must match"):
            r.validate(self.repo, "v1.0.0", self.first, [])
        self.git("tag", "v0.99.0")
        with self.assertRaisesRegex(ValueError, "historical layout"):
            r.validate(self.repo, "v0.99.0", self.head, [])
        self.git("tag", "v1.10.0")
        with self.assertRaisesRegex(ValueError, "greater than occupied"):
            r.validate(self.repo, "v1.0.0", self.head, [])
        self.git("update-ref", "refs/remotes/origin/main", self.first)
        with self.assertRaises(subprocess.CalledProcessError):
            r.validate(self.repo, "v1.0.0", self.head, [])

    def test_push_origin_and_retry(self):
        for changed in ({"forced": True}, {"deleted": True}, {"created": False}, {"before": self.first},
                        {"repository": {"full_name": "example/fork"}}, {"after": self.first}):
            with self.subTest(changed=changed), self.assertRaises(ValueError):
                r.tag_event(self.repo, "push", self.push | changed, self.push["ref"], self.head)
        retry = dict(repository=dict(full_name=r.REPO), inputs={"tag": "v1.0.0"})
        self.assertEqual(r.tag_event(self.repo, "workflow_dispatch", retry, "refs/heads/main", self.first),
                         ("v1.0.0", self.head))  # dispatch SHA never replaces the tag commit
        with self.assertRaises(ValueError):
            r.tag_event(self.repo, "workflow_dispatch", retry, "refs/heads/feature", self.first)
        with self.assertRaises(ValueError):
            r.tag_event(self.repo, "workflow_dispatch", retry | {"inputs": {"tag": "other/main"}}, "refs/heads/main", self.first)
        prior = dict(id=14, event="push", display_title="Release v1.0.0", repository={"full_name": r.REPO},
                     head_sha=self.head, status="completed", conclusion="cancelled")
        r.validate_retry_runs([prior], "v1.0.0", self.head, "19", True)
        manual = prior | {"event": "workflow_dispatch", "head_sha": self.first, "head_branch": "main"}
        good_job = dict(name=f"Verified v1.0.0 {self.head}", conclusion="success")
        with patch.object(r, "api", return_value=[{"jobs": [good_job]}]):
            r.validate_retry_runs([manual], "v1.0.0", self.head, "19", True)
        with patch.object(r, "api", return_value=[{"jobs": [good_job | {"name": f"Verified v1.0.0 {self.first}"}]}]), \
                self.assertRaisesRegex(ValueError, "no matching verified"):
            r.validate_retry_runs([manual], "v1.0.0", self.head, "19", True)
        with patch.object(r, "api", return_value=[{"jobs": []}]):
            r.validate_retry_runs([prior, manual], "v1.0.0", self.head, "19", True)
            with self.assertRaisesRegex(ValueError, "requires a verified"):
                r.validate_retry_runs([manual], "v1.0.0", self.head, "19", True)
        for records in ([], [prior | {"head_sha": self.first}], [prior | {"status": "in_progress"}], [prior | {"conclusion": "success"}],
                        [prior | {"repository": {"full_name": "example/fork"}}]):
            with self.subTest(records=records), self.assertRaises(ValueError):
                r.validate_retry_runs(records, "v1.0.0", self.head, "19", True)

    def test_preview_uses_real_head_and_never_touches_remote_or_source_refs(self):
        self.git("checkout", "--detach", "--quiet", self.head)
        self.git("branch", "-f", "main", self.first)
        original = self.git("show-ref")
        event = {"pull_request": {"head": {"sha": self.head}, "base": {"sha": self.first}}}
        with patch.object(r, "api", side_effect=AssertionError("network not allowed")), \
                patch.object(r, "remote_tag", side_effect=AssertionError("network not allowed")):
            result = r.identify(self.repo, "pull_request", event, "refs/pull/42/merge", "d" * 40)
        self.assertEqual(result["channel"], "preview")
        self.assertEqual((result["commit"], result["previous_commit"]), (self.head, self.first))
        self.assertEqual(self.git("show-ref"), original)
        self.assertEqual(self.git("status", "--porcelain"), "")

    def test_version_injection_preserves_bytes_and_fails_closed(self):
        original = b'// \xe4\xb8\xad\r\nvar Version = "0.55.0"\r\nconst ReleaseBuild = false\r\nconst Protocol = 2\r\n'
        p = self.file("internal/buildinfo/buildinfo.go", original)
        for event, production in (("push", True), ("workflow_dispatch", True), ("pull_request", False), ("", False)):
            p.write_bytes(original)
            with patch.dict(os.environ, GITHUB_EVENT_NAME=event):
                prepare(self.repo, "1.0.0")
            want = original.replace(b"0.55.0", b"1.0.0")
            self.assertEqual(p.read_bytes(), want.replace(b"false", b"true") if production else want)
        for bad in (original + original, original.replace(b"var Version", b"var DefaultVersion"),
                    original.replace(b"false", b"true"), original + b"var Version string\r\n"):
            p.write_bytes(bad)
            with self.assertRaises(ValueError):
                prepare(self.repo, "1.0.0")
            self.assertEqual(p.read_bytes(), bad)
        with self.assertRaises(ValueError):
            prepare(self.repo, "99999.0.0")
        other = self.tmp / "original.go"
        other.write_bytes(original)
        p.unlink()
        os.link(other, p)
        with self.assertRaisesRegex(ValueError, "unlinked regular file"):
            prepare(self.repo, "1.0.0")
        self.assertEqual(other.read_bytes(), original)

    def make_zip(self, base, plat, bad="", wrong=False, without=""):
        base.mkdir(parents=True, exist_ok=True)
        name = r.filename("1.0.0", plat)
        p = base / name
        files = {"LICENSE": b"license", "NOTICE": b"notice"}
        m = "0.99.0" if wrong else "1.0.0"
        if plat == "macos-arm64":
            files |= {"ModAVD.app/Contents/Info.plist": b"plist", "tools/modavd": b"cli", "tools/modavd-manager": b"gui",
                      "ModAVD.app/Contents/MacOS/ModAVD": b"app", "ModAVD.app/Contents/_CodeSignature/CodeResources": b"signature"}
            meta = dict(schema=4, tag="v" + m, managerVersion=m, platform=plat, revision=self.head,
                        builderRepo=r.TOOLS, builderCommit="b" * 40)
            files[".modavd-manager-build.json"] = json.dumps(meta).encode()
            files["SHA256SUMS.json"] = json.dumps({n: sha(v) for n, v in files.items()}).encode()
        else:
            if plat == "win-x64":
                files |= {"ModAVD.exe": b"gui", "tools/modavd.exe": b"cli"}
            else:
                files |= {"modavd-gui": b"gui", "modavd-gui-browser": b"browser gui", "modavd": b"cli", "README.txt": b"readme"}
                files.pop(without, None)
            files["LICENSES/Go-LICENSE.txt"] = b"go license"
            meta = dict(version=m, files={n: sha(v) for n, v in files.items()})
            if plat == "linux-x64":
                meta |= dict(revision=self.head, platform=plat)
            files["modavd-manager.json"] = json.dumps(meta).encode()
        if bad:
            files[bad] = b"unexpected"
        with zipfile.ZipFile(p, "w") as z:
            for n, v in files.items():
                z.writestr(n, v)
        return p

    def test_four_quorums_sorted_lf_and_mutations(self):
        for i, platforms in enumerate(((r.PLATFORMS[0],), r.PLATFORMS[:2], r.PLATFORMS[::2], r.PLATFORMS)):
            with self.subTest(platforms=platforms):
                dest = self.tmp / str(i)
                states = {p: ("success" if p in platforms else "failure") for p in r.PLATFORMS}
                hashes = {p: r.filehash(self.make_zip(dest, p)) for p in platforms}
                r.assemble(dest, "1.0.0", self.head, states, hashes, builder="b" * 40)
                table = (dest / "SHA256SUMS.txt").read_bytes()
                self.assertEqual(table, "".join(f"{hashes[p]}  {r.filename('1.0.0', p)}\n" for p in sorted(platforms)).encode())
                r.assemble(dest, "1.0.0", self.head, states, hashes, existing=True, builder="b" * 40)
                with self.assertRaisesRegex(ValueError, "Windows must succeed"):
                    r.assemble(dest, "1.0.0", self.head, states | {"win-x64": "failure"}, hashes, existing=True, builder="b" * 40)
                with self.assertRaisesRegex(ValueError, "cancelled"):
                    r.assemble(dest, "1.0.0", self.head, states | {"macos-arm64": "cancelled"}, hashes, existing=True, builder="b" * 40)
                with self.assertRaisesRegex(ValueError, "accepted"):
                    r.assemble(dest, "1.0.0", self.head, states, hashes | {"win-x64": "e" * 64}, existing=True, builder="b" * 40)
                (dest / "SHA256SUMS.txt").write_bytes(table.replace(b"\n", b"\r\n"))
                with self.assertRaisesRegex(ValueError, "checksum table"):
                    r.assemble(dest, "1.0.0", self.head, states, hashes, existing=True, builder="b" * 40)
        dest = self.tmp / "missing"
        win = self.make_zip(dest, "win-x64")
        with self.assertRaisesRegex(ValueError, "missing release artifact"):
            r.assemble(dest, "1.0.0", self.head, dict.fromkeys(r.PLATFORMS, "success"), {"win-x64": r.filehash(win)})
        mac = self.make_zip(dest, "macos-arm64")
        with self.assertRaisesRegex(ValueError, "identity"):
            r.check_zip(mac, "macos-arm64", "1.0.0", self.head, "c" * 40)
        for plat in r.PLATFORMS:
            wrong = self.make_zip(dest, plat, wrong=True)
            with self.assertRaises(ValueError):
                r.check_zip(wrong, plat, "1.0.0", self.head, "b" * 40)
            damaged = self.make_zip(dest, plat, bad="LICENSE")
            with self.assertRaisesRegex(ValueError, "SHA-256"):
                r.check_zip(damaged, plat, "1.0.0", self.head, "b" * 40)
            extra = self.make_zip(dest, plat, bad="other-program")
            with self.assertRaises(ValueError):
                r.check_zip(extra, plat, "1.0.0", self.head, "b" * 40)
        for program in ("modavd", "modavd-gui", "modavd-gui-browser"):
            with self.assertRaisesRegex(ValueError, "incomplete Linux archive"):
                r.check_zip(self.make_zip(dest, "linux-x64", without=program), "linux-x64", "1.0.0", self.head)

    def test_assemble_and_publish_cli_with_fake_github_only(self):
        incoming, assets, notes = self.tmp / "incoming", self.tmp / "bundle/assets", self.tmp / "bundle/notes.md"
        win = self.make_zip(incoming / "win-x64", "win-x64")
        linux = self.make_zip(incoming / "linux-x64", "linux-x64")
        eventfile = self.tmp / "event.json"
        eventfile.write_bytes(json.dumps(self.push).encode())
        env = dict(WIN_RESULT="success", MAC_RESULT="skipped", LINUX_RESULT="success", WIN_SHA=r.filehash(win),
                   LINUX_SHA=r.filehash(linux), MAC_SHA="", GITHUB_EVENT_NAME="push", GITHUB_REF=self.push["ref"],
                   GITHUB_SHA=self.head, GITHUB_EVENT_PATH=str(eventfile))
        flags = ["--assets", str(assets), "--notes", str(notes), "--version", "1.0.0",
                 "--commit", self.head, "--previous", self.first]
        with patch.dict(os.environ, env), cwd(self.repo), patch.object(sys, "argv", ["release", "assemble", "--incoming", str(incoming), *flags]):
            r.main()
        self.assertIn("omitted on manual retry", notes.read_text(encoding="utf-8"))
        self.assertIn("Change from an unpublished tag", notes.read_text(encoding="utf-8"))
        real_run = subprocess.run
        calls = []

        def fake_process(cmd, *args, **kw):
            if cmd[0] == "gh":
                self.assertEqual(cmd[:4], ["gh", "release", "create", "v1.0.0"])
                self.assertIn("--verify-tag", cmd)
                self.assertNotIn("--target", cmd)
                self.assertEqual({Path(s).name for s in cmd[-3:]}, {p.name for p in assets.iterdir()})
                calls.append(cmd)
                return subprocess.CompletedProcess(cmd, 0)
            self.assertEqual(cmd[0], "git")  # no unexpected process or network calls
            return real_run(cmd, *args, **kw)

        def fake_api(path, *args):
            if "/releases?" in path:
                return [self.releases]
            if "/git/ref/tags/" in path:
                return {"object": {"sha": "a" * 40, "type": "tag"}}
            if "/git/tags/" in path:
                return {"object": {"sha": self.head, "type": "commit"}}
            self.assertTrue(path.endswith("/releases/tags/v1.0.0"), path)
            return official("v1.0.0", assets=[dict(name=p.name, state="uploaded", size=p.stat().st_size,
                            digest="sha256:" + r.filehash(p)) for p in assets.iterdir()])

        with patch.dict(os.environ, env), cwd(self.repo), patch.object(r.subprocess, "run", side_effect=fake_process), \
                patch.object(r, "api", side_effect=fake_api), patch.object(sys, "argv", ["release", "publish", *flags]):
            r.main()
            notes.write_bytes(b"modified notes")
            with self.assertRaisesRegex(ValueError, "release notes changed"):
                r.main()
            with patch.dict(os.environ, {"GITHUB_EVENT_NAME": "pull_request"}), self.assertRaises(ValueError):
                r.main()
        self.assertEqual(len(calls), 1)
        damaged = fake_api("fake/releases/tags/v1.0.0")
        damaged["assets"][0]["digest"] = "sha256:" + "0" * 64
        with self.assertRaisesRegex(ValueError, "published asset mismatch"):
            r.confirm_published(damaged, assets, "v1.0.0")

    def test_merged_builder_gate_and_no_floating_fallback(self):
        values = {"merge_base_commit": {"sha": "b" * 40}}
        with patch.object(r, "all_releases", return_value=self.releases), patch.object(r, "remote_tag", return_value=self.head), \
                patch.object(r, "api", return_value=values):
            result = r.identify(self.repo, "push", self.push, self.push["ref"], self.head)
            self.assertEqual(result["builder"], "b" * 40)
            values["merge_base_commit"]["sha"] = self.first
            with self.assertRaisesRegex(ValueError, "not in organization main"):
                r.identify(self.repo, "push", self.push, self.push["ref"], self.head)
            self.file("scripts/macos-builder.sha", b"")
            with self.assertRaisesRegex(ValueError, "release blocked"):
                r.identify(self.repo, "push", self.push, self.push["ref"], self.head)

    def test_preview_builder_accepts_only_main_or_current_official_pr_head(self):
        pin = "b" * 40
        pr = dict(state="open", head={"sha": pin}, base={"ref": "main", "repo": {"full_name": r.TOOLS}})
        def check(prs):
            return patch.object(r, "api", side_effect=[{"merge_base_commit": {"sha": "a" * 40}}, [prs]])
        with check([pr]):
            r.verify_preview_builder(pin)
        with patch.object(r, "api", return_value={"merge_base_commit": {"sha": pin}}):
            r.verify_preview_builder(pin)
        for candidate in (pr | {"state": "closed"}, pr | {"head": {"sha": "c" * 40}},
                          pr | {"base": {"ref": "release/0.55", "repo": {"full_name": r.TOOLS}}},
                          pr | {"base": {"ref": "main", "repo": {"full_name": "other/ModAVD"}}}):
            with check([candidate]), self.assertRaisesRegex(ValueError, "exact head"):
                r.verify_preview_builder(pin)

    def test_preview_window_only_nonblank_screenshot(self):
        try:
            from PIL import Image, ImageDraw
        except ModuleNotFoundError:
            self.skipTest("Pillow is only required by the PR window capture")
        import io
        import linux_component_screenshot as screen
        img = Image.new("RGB", (600, 400), "white")
        self.assertIsNone(screen.content_stamp(img))
        draw = ImageDraw.Draw(img)
        draw.rectangle((0, 0, 600, 10), fill="black")
        draw.ellipse((290, 190, 310, 210), fill="grey")
        self.assertIsNone(screen.content_stamp(img), "title border and spinner are not rendered content")
        for y in range(50, 350, 50):
            for x in range(30, 550, 80):
                draw.rectangle((x, y, x + 24, y + 13), fill="#263d5a")
        self.assertIsNotNone(screen.content_stamp(img))
        png = io.BytesIO()
        img.save(png, "PNG")
        with tempfile.TemporaryDirectory() as d:
            output = Path(d) / "manager-linux-gtk.png"
            with patch.dict(os.environ, {"GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": "push", "DISPLAY": ":99"}):
                with self.assertRaisesRegex(RuntimeError, "PR preview"):
                    screen.capture("123", output)
            with patch.dict(os.environ, {"GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": "pull_request", "DISPLAY": ":99"}), \
                    patch.object(screen.subprocess, "run", return_value=subprocess.CompletedProcess([], 0, png.getvalue())) as call, \
                    patch.object(screen.time, "sleep"):
                with self.assertRaisesRegex(RuntimeError, "numbered Manager window"):
                    screen.capture("root", output)
                screen.capture("123", output)
                self.assertEqual(call.call_count, 2)
                self.assertEqual(call.call_args.args[0][:4], ["/usr/bin/import", "-silent", "-window", "123"])
            with Image.open(output) as saved:
                self.assertEqual(saved.size, img.size)
                self.assertEqual(saved.tobytes(), img.tobytes())
                self.assertFalse(saved.info)

    def test_pr_scope(self):
        patterns = ci_scope.embed_patterns("HEAD")
        for paths, expected in [
            ([], (False, False, False)),
            (["README.md", "changelog.d/a.fix.md"], (True, True, False)),
            (["internal/emu/a_test.go", "README.md"], (False, False, True)),
            (["scripts/test_a.py", "scripts/test_b.mjs", "README.md"], (False, True, True)),
            (["scripts/test_a.py", "b_linux_test.go"], (False, True, True)),
            (["scripts/test_a.py", "b_darwin_test.go"], (False, False, True)),
            (["scripts/test_a.py", "common.go"], (False, False, False)),
            (["scripts/nested/test_a.py"], (False, False, False)),
            (["scripts/test_a.ps1"], (False, False, False)),
            (["a_windows.go", "b_linux_test.go"], (False, True, False)),
            (["a_windows_test.go"], (False, True, True)),
            (["a_linux.go", "go.mod"], (False, False, False)),
            (["common.go", "b_windows_test.go"], (False, False, False)),
            (["internal/ui/web/a_windows_test.go"], (False, False, False)),
            (["internal/guest/proxyd/guide.md"], (False, False, False)),
            (["internal/i18n/locales/file_linux.go"], (False, False, False)),
            (["a_darwin.go"], (False, False, False)),
        ]:
            with self.subTest(paths=paths):
                flags = ci_scope.scope(paths, patterns)
                self.assertEqual((flags["docs_only"], flags["skip_macos"], flags["tests_only"]), expected)
        self.assertIn("omitted from preview", r.platform_notes(dict.fromkeys(r.PLATFORMS, "skipped"), preview=True))
        self.assertIn("manual retry", r.platform_notes(dict.fromkeys(r.PLATFORMS, "skipped")))

    def test_scope_follows_new_go_embed_directives(self):
        self.file("pkg/files.go", "package files\n//go:embed all:assets extras/*.md generated/*_test.go\n")
        self.commit("new embedded inputs")
        with cwd(self.repo):
            patterns = ci_scope.embed_patterns("HEAD")
            for path in ("pkg/assets/nested/guide.md", "pkg/extras/doc.md", "pkg/generated/x_windows_test.go"):
                self.assertFalse(any(ci_scope.scope([path], patterns).values()), path)
            self.assertTrue(ci_scope.scope(["other/assets/guide.md"], patterns)["docs_only"])
            self.assertTrue(ci_scope.scope(["pkg/extras/doc_test.go"], patterns)["tests_only"])

    def test_quoted_and_unrecognized_embeds_stay_local_to_the_package(self):
        self.file("pkg/files.go", 'package files\n//go:embed "all:two words" `more files/*.md`\n')
        self.file("other/files.go", 'package other\n//go:embed assets/[a-z]*\n')
        self.commit("more embedded inputs")
        with cwd(self.repo):
            patterns = ci_scope.embed_patterns("HEAD")
        for path in ("pkg/two words/notes.md", "pkg/more files/one.md", "other/assets/notes.md", "other/README.md"):
            self.assertFalse(any(ci_scope.scope([path], patterns).values()), path)
        for path in ("pkg/readme.md", "other-docs/assets/notes.md", "docs/guide.md"):
            self.assertTrue(ci_scope.scope([path], patterns)["docs_only"], path)

    def test_scope_uses_both_sides_of_a_move_and_ignores_base_drift(self):
        self.file("common.go", "package main\n")
        self.commit("shared code")
        base = self.git("rev-parse", "HEAD")
        self.git("switch", "-qc", "topic")
        self.git("mv", "common.go", "foo_windows_test.go")
        self.commit("move")
        pr = {"head": {"sha": self.git("rev-parse", "HEAD")}, "base": {"sha": base}}
        with cwd(self.repo):
            paths = ["common.go", "foo_windows_test.go"]
            self.assertEqual(ci_scope.changed_paths(pr, True), [])
            self.assertEqual(ci_scope.changed_paths(pr, False), [])
            self.git("switch", "-q", "main")
            self.file("other.go", "package main\n")
            self.commit("unrelated")
            self.git("merge", "--quiet", "--no-ff", "-m", "merge", "topic")
            self.assertEqual(ci_scope.changed_paths(pr, False), paths)
            self.assertEqual(ci_scope.changed_paths(pr, True), paths + ["other.go"])
            pr["base"]["sha"] = "0" * 40
            self.assertEqual(ci_scope.changed_paths(pr, True), [])
            pr["base"]["sha"] = self.git("rev-parse", "HEAD^1")
            self.assertEqual(ci_scope.changed_paths(pr, True), paths + ["other.go"])
            self.assertEqual(ci_scope.changed_paths({"head": {"sha": base}}, False), [])

    def test_macos_pr_routing(self):
        # (portable merge tests, native head preview, other previews)
        for paths, expected in [
            ([], (True, True, True)),
            (["README.md"], (False, False, False)),
            (["cmd/main.go"], (True, True, True)),
            (["go.mod"], (True, True, True)),
            (["build.ps1"], (True, True, True)),
            ([".github/workflows/release.yml"], (True, True, True)),
            ([".github/workflows/ci.yml"], (True, False, False)),
            (["scripts/test_a.py"], (False, False, False)),
            (["a_darwin_test.go"], (True, False, False)),
            (["a_windows.go"], (False, False, True)),
        ]:
            with self.subTest(paths=paths):
                f = ci_scope.preview_flags(paths, paths, [], [])
                self.assertEqual((not f["skip_portable"], not (f["skip_preview"] or f["skip_macos"]),
                                  not f["skip_preview"]), expected)
        # A base advance or changed embed directive can require only one side.
        f = ci_scope.preview_flags(["a_windows.go"], ["a_windows.go", "other.go"], [], [])
        self.assertTrue(f["skip_portable"])
        self.assertFalse(f["skip_macos"])
        f = ci_scope.preview_flags(["a_windows.go"], ["a_windows.go"], ["a_windows.go"], [])
        self.assertFalse(f["skip_portable"])
        self.assertTrue(f["skip_macos"])

    def test_workflow_permission_boundary(self):
        workflow = (HERE.parent / ".github/workflows/release.yml").read_text(encoding="utf-8")
        before, publish = workflow.split("\n  publish:\n")
        self.assertNotIn("contents: write", before)
        self.assertEqual(publish.count("contents: write"), 1)
        self.assertIn("needs.validate.outputs.channel == 'release'", publish)
        self.assertIn("needs.windows.result == 'success'", publish)
        self.assertIn("needs.assemble.result == 'success'", publish)
        self.assertIn("scripts/ci_scope.py --preview", before)
        self.assertIn("if: steps.scope.outputs.skip_preview != 'true'", before)
        self.assertNotIn("--preview", publish)
        self.assertIn("!cancelled()", publish)
        self.assertIn("name: release-assembled", publish)
        self.assertIn("name: preview-macos-manager-reuse", before)
        self.assertNotIn("macos-reuse", publish)
        # The jobs API reports cancelled for a queued job that needs.macos.result calls abandoned.
        before_download = before.split("\n  assemble:\n")[1].split("      - uses:", 1)[0]
        self.assertIn("needs.macos.result == 'cancelled' || needs.macos.result == 'abandoned'", before_download)
        self.assertIn("needs.macos.outputs.started", before_download)
        self.assertIn("exit 1", before_download)
        self.assertIn("GITHUB_STEP_SUMMARY", before_download)
        self.assertIn("needs.macos.result == 'failure'", before_download)
        mac = before.split("\n  macos:\n")[1].split("\n  assemble:\n")[0]
        self.assertIn("ref: ${{ github.sha }}", mac)
        self.assertIn("ref: ${{ needs.validate.outputs.commit }}", mac)
        self.assertIn("directory: portable", mac)
        proof = before.split("PR only - consume the actual signed ZIP", 1)[1].split("      - id: mac_screenshot", 1)[0]
        self.assertEqual(proof.count("if: github.event_name == 'pull_request'"), 2)
        self.assertIn("macos_component_reuse.py", proof)
        for platform, marker in (("macos", "mac_screenshot"), ("linux", "linux_screenshot")):
            name = f"preview-{platform}-manager-screenshot"
            screenshot = before.split(f"      - id: {marker}", 1)[1].split("# An accepted build", 1)[0]
            self.assertIn("if: github.event_name == 'pull_request'", screenshot)
            self.assertIn(f"name: {name}", screenshot)
            self.assertNotIn(name, publish)
        self.assertNotIn("pull_request_target", workflow)
        self.assertNotIn("workflow_run:", workflow)
        self.assertNotIn("run-id:", workflow)
        self.assertNotIn("ref: main", workflow)
        self.assertEqual(workflow.count("uses: actions/checkout"), workflow.count("persist-credentials: false"))
        action = (HERE.parent / ".github/actions/portable-macos/action.yml").read_text(encoding="utf-8")
        for line in (workflow + action).splitlines():
            if line.strip() in ("- uses: $/.github/actions/portable-macos", "uses: $/.github/actions/portable-macos"):
                continue
            if "uses: " in line:
                self.assertRegex(line, r"@[a-f0-9]{40}\b")


if __name__ == "__main__":
    unittest.main()
