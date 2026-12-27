"""Check scaled process deadlines and fault detection without editing source."""
from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile


SUBTESTS = {
    "TestCompactBudgetControlledTimeout": ("convert", "compare"),
    "TestCompactBudgetShortDeadline": ("convert", "compare"),
    "TestCompactTimeout": ("saturate",),
    "TestCompactBudgetThresholdPipeline": ("-512", "0", "512"),
}

# A fault must fail the intended assertion. Sibling subtests must still pass.
FAILURES = {
    "TestCompactTimeout": ("saturate", "got 30m0s want 2562047h47m16.854775807s"),
    "TestCompactBudgetContext": ("", "context lost parent cancellation"),
    "TestCompactResultGrowth": ("", "OnDiskDeltaBytes:1048576"),
    "TestCompactBudgetThresholdPipeline": ("-512", "Skipped:false"),
}


def expected_result(run: subprocess.CompletedProcess, test: str, fault: bool) -> bool:
    child, message = FAILURES[test] if fault else ("", "")
    expected = [("FAIL" if fault else "PASS", test)]
    for sub in SUBTESTS.get(test, ()):
        expected.append(("FAIL" if sub == child else "PASS", f"{test}/{sub}"))
    verdicts = re.findall(r"^[ \t]*--- (PASS|FAIL|SKIP): (\S+) \(", run.stdout, re.MULTILINE)
    errors = ("[build failed]", "[setup failed]", "panic:", "fatal error:", "signal: ", "Exception 0x")
    return (run.returncode == (1 if fault else 0) and sorted(verdicts) == sorted(expected)
            and message in run.stdout and not any(err in run.stdout for err in errors))


def replace_once(source: str, old: str, new: str) -> str:
    if source.count(old) != 1:
        raise RuntimeError(f"expected one source marker: {old!r}")
    return source.replace(old, new, 1)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go")
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--case", choices=["scaled-deadline", "overflow", "lost-cancel", "lost-growth", "lost-skip", "measure-after-flush"])
    args = parser.parse_args()
    src = Path(__file__).resolve().parent.parent
    target = src / "internal/emu/disk/compact_policy.go"
    original = target.read_text(encoding="utf-8")
    args.out = args.out.resolve()
    if os.path.dirname(args.go):
        args.go = str(Path(args.go).resolve())
    args.out.mkdir(parents=True, exist_ok=True)
    env = {**os.environ, "GOTOOLCHAIN": "local", "GOPROXY": "off"}
    cases = [
        ("scaled-deadline", replace_once(original,
            "work := max(virtual, allocated, onDisk)",
            "return 3 * time.Second\n\twork := max(virtual, allocated, onDisk)"),
         "TestCompactBudgetShortDeadline"),
        ("overflow", replace_once(original, "return time.Duration(math.MaxInt64)", "return floor"),
         "TestCompactTimeout"),
        ("lost-cancel", replace_once(original, "return context.WithCancel(ctx)",
            "return context.WithCancel(context.Background())"), "TestCompactBudgetContext"),
        ("lost-growth", replace_once(original, "OnDiskDeltaBytes: after - before",
            "OnDiskDeltaBytes: Reclaimable(before, after)"), "TestCompactResultGrowth"),
    ]
    disk = src / "internal/emu/disk/disk.go"
    disk_source = disk.read_text(encoding="utf-8")
    cases.append(("lost-skip", replace_once(disk_source,
        "if estimate != nil && *estimate < threshold {", "if false {"),
        "TestCompactBudgetThresholdPipeline"))
    cases.append(("measure-after-flush", replace_once(disk_source,
        "func syncFile(path string) error {", """func syncFile(path string) error {
	defer func() {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil { panic(err) }
		if _, err := f.Write(bytes.Repeat([]byte{0x97}, 1<<20)); err != nil { f.Close(); panic(err) }
		if err := f.Close(); err != nil { panic(err) }
	}()
"""), "TestCompactBudgetMeasuresAfterSync"))
    selected = [case for case in cases if not args.case or case[0] == args.case]

    def check(name: str, test: str, overlay: Path | None = None) -> None:
        pattern = f"^{test}$"
        if test == "TestCompactTimeout":
            pattern += "/^saturate$"
        if test == "TestCompactBudgetControlledTimeout":
            pattern += "/^(convert|compare)$"
        command = [args.go, "test", "-count=1", "-v", f"-run={pattern}"]
        if overlay is not None:
            command.append(f"-overlay={overlay}")
        run_env = {**env, "MODAVD_TEST_COMPACT_SHORT_BUDGET": "1"} if test == "TestCompactBudgetShortDeadline" else env
        policy = test in ("TestCompactTimeout", "TestCompactBudgetContext", "TestCompactResultGrowth")
        package = "./internal/emu/disk" if policy else "./internal/emu"
        log = args.out / f"{name}.log"
        try:
            run = subprocess.run([*command, package], cwd=src, env=run_env,
                                 stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                 encoding="utf-8", errors="replace", timeout=90)
        except subprocess.TimeoutExpired as exc:
            partial = exc.stdout or ""
            if isinstance(partial, bytes):
                partial = partial.decode("utf-8", errors="replace")
            log.write_text(partial, encoding="utf-8")
            raise RuntimeError(f"{name}: {test} timed out after {exc.timeout}s, see {log}") from exc
        log.write_text(run.stdout, encoding="utf-8")
        fault = overlay is not None and test in FAILURES
        if not expected_result(run, test, fault):
            raise RuntimeError(f"{name}: unexpected result for {test}\n{run.stdout}")
        print(f"{name}: {'regression detected' if fault else 'passed'}", flush=True)

    # ShortDeadline needs the scaled budget. Exercise the same two stages with
    # the unmodified three-second process timeout before enabling the overlay.
    for name, _, test in selected:
        baseline = "TestCompactBudgetControlledTimeout" if name == "scaled-deadline" else test
        check(f"{name}-baseline", baseline)

    with tempfile.TemporaryDirectory(prefix="compact-overlay-", dir=args.out) as tmp:
        tmp = Path(tmp)
        for name, changed, test in selected:
            source = disk if name in ("lost-skip", "measure-after-flush") else target
            replacement = tmp / f"{name}.go"
            replacement.write_text(changed, encoding="utf-8")
            overlay = tmp / f"{name}.json"
            overlay.write_text(json.dumps({"Replace": {str(source): str(replacement)}}), encoding="utf-8")
            check(name, test, overlay)


if __name__ == "__main__":
    main()
