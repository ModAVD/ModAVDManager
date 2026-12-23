"""Offline checks for the paired CPU measurements."""

import importlib.util
from pathlib import Path
import tempfile
import unittest


spec = importlib.util.spec_from_file_location("android_workloads", Path(__file__).with_name("android.py"))
bench = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bench)


def samples(arm_ns=40):
    def process(ns):
        return [[1000 if i < bench.WARMUP else ns] * 5 + [i] * 5 for i in range(bench.TRIALS)]
    return {"aarch64": [process(arm_ns)], "x86_64": [process(10)]}


class AndroidWorkloadsTest(unittest.TestCase):
    def test_stock_baseline_still_requires_same_image(self):
        def result(name, fingerprint="stock"):
            guest = {"ro.dalvik.vm.native.bridge": name, "ro.build.fingerprint": fingerprint}
            return bench.report(guest, "b" * 64, {}, samples())

        candidate = result(bench.BRIDGES["digitalis"])
        baseline = result(bench.BRIDGES["google"])
        bench.compare(candidate, baseline)
        with self.assertRaisesRegex(ValueError, "guest"):
            bench.compare(candidate, result(bench.BRIDGES["google"], "different"))
        with self.assertRaisesRegex(ValueError, "guest"):
            bench.compare(candidate, result("unknown"))
        with self.assertRaisesRegex(ValueError, "guest"):
            bench.pool([candidate, baseline])

    def test_keeps_slow_timed_trials(self):
        raw = samples()
        raw["aarch64"][0][-1][0] = 120
        result = bench.summarize(raw)["deflate"]
        self.assertEqual(result["mean_ns"]["aarch64"], 50)
        self.assertEqual(result["median_ns"]["aarch64"], 40)
        self.assertEqual(result["arm_over_native"], 0.2)

    def test_checks_warmups_and_every_process(self):
        for trial in (0, bench.TRIALS - 1):
            raw = samples()
            for arch in bench.ARCH:
                raw[arch].append(samples()[arch][0])
            raw["aarch64"][1][trial][-1] += 1
            with self.assertRaisesRegex(ValueError, "output mismatch"):
                bench.summarize(raw)

    def test_pool_recomputes_means_and_speedups(self):
        def case(ns, bridge):
            raw = samples(ns)
            result = bench.report({}, bridge * 64, {}, raw)
            result["summary"] = {}
            return result

        pooled = bench.pool([case(10, "a"), case(30, "a")])
        self.assertEqual(pooled["processes_per_input_per_abi"], [1, 1])
        self.assertAlmostEqual(pooled["arm_over_native_geomean"], 0.5)
        bench.compare(pooled, bench.pool([case(30, "b"), case(50, "b")]))
        self.assertAlmostEqual(pooled["aarch64_speedup_geomean"], 2.0)
        self.assertAlmostEqual(pooled["x86_64_speedup_geomean"], 1.0)

    def test_pool_rejects_mixed_builds_and_bad_trials(self):
        a = bench.report({}, "a" * 64, {}, samples())
        b = bench.report({}, "b" * 64, {}, samples())
        with self.assertRaisesRegex(ValueError, "bridge"):
            bench.pool([a, b])
        b["bridge_sha256"] = a["bridge_sha256"]
        b["warmup"] += 1
        with self.assertRaisesRegex(ValueError, "warmup"):
            bench.pool([a, b])
        b["warmup"] -= 1
        b["samples"]["x86_64"][0][0][-1] += 1
        with self.assertRaisesRegex(ValueError, "output mismatch"):
            bench.pool([a, b])

    def test_rejects_invalid_offline_measurements(self):
        for index, value in [(0, True), (0, 1.5), (1, float("nan")), (-1, -1), (-1, 1 << 32)]:
            with self.subTest(index=index, value=value):
                raw = samples()
                for arch in bench.ARCH:
                    raw[arch][0][0][index] = value
                with self.assertRaisesRegex(ValueError, "invalid measurements"):
                    bench.summarize(raw)

    def test_rejects_pooled_measurements_as_raw_input(self):
        original = bench.report({}, "a" * 64, {}, samples())
        pooled = bench.pool([original])
        with self.assertRaisesRegex(ValueError, "raw"):
            bench.pool([original, pooled])

    def test_duplicate_input_files(self):
        with tempfile.TemporaryDirectory() as tmp:
            original = Path(tmp) / "original"
            original.touch()
            copy = Path(tmp) / "copy"
            copy.touch()
            alias = Path(tmp) / "alias"
            alias.hardlink_to(original)
            self.assertFalse(bench.duplicate_inputs([original, copy]))
            self.assertTrue(bench.duplicate_inputs([original, original]))
            self.assertTrue(bench.duplicate_inputs([original, alias]))

    def test_rejects_wrong_bridge_before_staging(self):
        def adb(*args):
            self.assertEqual(args[0], "shell")
            self.assertIn(args[1], ("getprop", "sha256sum"))
            if args[1] == "sha256sum":
                return "0" * 64
            return {"ro.product.cpu.abi": "x86_64", "ro.product.cpu.abilist64": "x86_64,arm64-v8a",
                    "ro.dalvik.vm.native.bridge": "libberberis_arm64.so",
                    "ro.build.version.sdk": "37"}.get(args[2], "")

        with tempfile.TemporaryDirectory() as tmp:
            file = Path(tmp) / "bridge.so"
            file.write_bytes(b"unexpected")
            with self.assertRaisesRegex(ValueError, "different native bridge"):
                bench.measure(adb, Path(tmp), 1, file)

    def test_rejects_missing_process_and_zero_time(self):
        raw = samples()
        raw["aarch64"].clear()
        with self.assertRaises(ValueError):
            bench.summarize(raw)
        with self.assertRaises(ValueError):
            bench.summarize(samples(0))

    def test_uses_throughput_and_checks_binary_identity(self):
        def case(arm_ns):
            raw = samples(arm_ns)
            return dict(columns=bench.SCENES, sha256={"aarch64": "a", "x86_64": "x"},
                        warmup=bench.WARMUP, guest={}, samples=raw, summary=bench.summarize(raw))

        base, candidate = case(40), case(20)
        bench.compare(candidate, base)
        self.assertAlmostEqual(candidate["aarch64_speedup_geomean"], 2)
        self.assertAlmostEqual(candidate["x86_64_speedup_geomean"], 1)
        candidate["sha256"]["aarch64"] = "different"
        with self.assertRaises(ValueError):
            bench.compare(candidate, base)


if __name__ == "__main__":
    unittest.main()
