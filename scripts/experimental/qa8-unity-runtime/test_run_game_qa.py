from pathlib import Path
import json
import tempfile
import unittest

import run_game_qa as m


class Guards(unittest.TestCase):
    def setUp(self):
        self.responses = {
            ("emu", "avd", "name"): "mas_8\nOK",
            ("shell", "getprop", "ro.build.version.sdk"): "37",
            ("shell", "getenforce"): "Enforcing",
            ("shell", "su", "0", "id"): "uid=0(root) gid=0(root)",
            ("shell", "pm", "path", m.PKG): "package:/app/base.apk",
            ("shell", "sha256sum", "/app/base.apk"): m.EXPECTED + " /app/base.apk",
            ("shell", "pidof", m.PKG): "3079",
            ("shell", "dumpsys", "activity", "activities"): "topResumedActivity=ActivityRecord{42 u0 " + m.PKG + "/.AgreementWebActivity}",
            ("shell", "su", "0", "cat", "/proc/3079/maps"): "libunity.so\nlibil2cpp.so",
            ("forward", "--list"): "emulator-20080 tcp:30001 tcp:27042",
        }

    def adb(self, *args):
        return self.responses[args]

    def test_expected_identity(self):
        self.assertEqual(m.validate(self.adb, 30001), "3079")

    def test_rejects_wrong_instance_api_root_or_security(self):
        mutations = [
            (("emu", "avd", "name"), "mas_0\nOK"),
            (("shell", "getprop", "ro.build.version.sdk"), "36"),
            (("shell", "getenforce"), "Permissive"),
            (("shell", "su", "0", "id"), "uid=2000(shell)"),
            (("shell", "pm", "path", m.PKG), "package:/app/base.apk\npackage:/split.apk"),
            (("shell", "sha256sum", "/app/base.apk"), "bad /app/base.apk"),
            (("shell", "pidof", m.PKG), "3079 3080"),
            (("shell", "dumpsys", "activity", "activities"), "topResumedActivity="+m.PKG+"/.MainActivity"),
            (("shell", "dumpsys", "activity", "activities"), "topResumedActivity="+m.PKG+"/.AgreementWebActivityOther"),
            (("shell", "su", "0", "cat", "/proc/3079/maps"), "libunity.so\nlibil2cpp.so\nlibanogs.so"),
            (("forward", "--list"), "emulator-20000 tcp:30001 tcp:27042"),
            (("forward", "--list"), "emulator-20080 tcp:30001 tcp:27042\nemulator-20000 tcp:30001 tcp:27042"),
        ]
        for key, changed in mutations:
            with self.subTest(key=key, changed=changed):
                old = self.responses[key]
                self.responses[key] = changed
                try:
                    with self.assertRaises(RuntimeError):
                        m.validate(self.adb, 30001)
                finally:
                    self.responses[key] = old

    def test_rejects_process_restart(self):
        with self.assertRaises(RuntimeError):
            m.validate(self.adb, 30001, "1234")

    def test_root_metadata(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            avd = root / "avd" / "mas_8.avd"
            avd.mkdir(parents=True)
            (avd.parent / "mas_8.ini").write_text(f"path={avd}\ntarget=android-37.0\n", encoding="utf8")
            cfg = avd / "config.ini"
            cfg.write_text("avd.ini.displayname=HighFPS-QA\nhw.lcd.vsync=240\n", encoding="utf8")
            (root / "mas-avd.json").write_text(json.dumps({"instances":{"8":{"engine":"next","initialized":True}}}), encoding="utf8")
            adb = root / "sdk" / "platform-tools" / "adb.exe"
            adb.parent.mkdir(parents=True)
            adb.touch()
            self.assertEqual(m.verify_root(root), adb)
            cfg.write_text("avd.ini.displayname=Not-QA\nhw.lcd.vsync=240\n", encoding="utf8")
            with self.assertRaises(RuntimeError):
                m.verify_root(root)

    def test_rejects_trace_output_inside_repository(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            repo = base / "repo"
            child = repo / "scripts"
            child.mkdir(parents=True)
            output = base / "out"
            output.mkdir()
            self.assertEqual(m.verify_out_dir(output, repo), output.resolve())
            for unsafe in (repo, child):
                with self.subTest(unsafe=unsafe), self.assertRaises(RuntimeError):
                    m.verify_out_dir(unsafe, repo)


class Rates(unittest.TestCase):
    def test_app_and_compositor_measured_separately(self):
        trace = "\n".join([
            "x 1.000: tracing_mark_write: B|3079|eglSwapBuffers",
            "x 1.004: tracing_mark_write: B|3079|eglSwapBuffers",
            "x 1.008: tracing_mark_write: B|3079|eglSwapBuffers",
            "x 1.000: tracing_mark_write: B|3079|QueuePresentKHR",
            "x 1.004: tracing_mark_write: B|3079|QueuePresentKHR",
            "x 1.008: tracing_mark_write: B|3079|QueuePresentKHR",
            "x 1.002: tracing_mark_write: B|42|eglSwapBuffers",
            "x 1.000: tracing_mark_write: B|54|presentDisplay display:0",
            "x 1.008: tracing_mark_write: B|54|presentDisplay display:0",
        ])
        rates = m.parse_rates(trace, "3079")
        self.assertEqual(rates["eglSwapBuffers"], {"count":3,"fps":250.0,"p50_ms":4.0})
        self.assertEqual(rates["QueuePresentKHR"]["count"], 3)
        self.assertEqual(rates["SF:presentDisplay display:0"]["fps"], 125.0)

    def test_compositor_only_cannot_pass(self):
        trace = "x 1.000: tracing_mark_write: B|54|presentDisplay display:0"
        with self.assertRaises(RuntimeError):
            m.parse_rates(trace, "3079")


if __name__ == "__main__":
    unittest.main()
