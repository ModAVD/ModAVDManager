"""Check resolution regressions with Go source overlays, without editing the checkout.

python scripts/test_resolution_guards.py --go <go.exe> --out <result.json>
All named tests must pass without overlays first. Each variant must then
compile and fail only its named behavior test.
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import re
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
# name, source, package, test, before, after, optional start and end markers.
# Scope repeated expressions to one operation, even when the test exercises both.
CASES = [
    ("new default", "internal/avd/avd.go", "avd", "TestResolutionCreateSwitchAndReboot",
     "DefaultResolution = 1080", "DefaultResolution = 720"),
    ("1080 density", "internal/avd/avd.go", "avd", "TestResolutionCreateSwitchAndReboot",
     "width, height, density = 1920, 1080, 280", "width, height, density = 1920, 1080, 240"),
    ("portrait recognition", "internal/avd/avd.go", "avd", "TestResolutionLegacy",
     "(w == 1920 && h == 1080) || (w == 1080 && h == 1920)", "w == 1920 && h == 1080"),
    ("orientation fallback", "internal/avd/avd.go", "avd", "TestDPIAndOrientation",
     "if h > w {", "if false && h > w {", "func orientationFor("),
    ("portrait canvas", "internal/avd/avd.go", "avd", "TestResolutionCreateSwitchAndReboot",
     "if h > w {", "if false && h > w {", "func displayChanges("),
    ("update persistence", "internal/avd/avd.go", "avd", "TestResolutionCreateSwitchAndReboot",
     "changes = append(changes, displayChanges(in.Config, res, orientation, dpi)...)", "_, _, _ = res, orientation, dpi"),
    ("pre-boot preset", "internal/avd/avd.go", "avd", "TestResolutionCreateSwitchAndReboot",
     "displayChanges(cfg, resolutionFor(cfg), \"\", dpi)", "displayChanges(cfg, 720, \"\", dpi)"),
    ("pre-boot dpi", "internal/avd/avd.go", "avd", "TestDPIAndOrientation",
     "changes := DisplayChanges(cfg, DPIMeta(r.InstanceMeta(i)))", "changes := DisplayChanges(cfg, 0)"),
    ("orientation key", "internal/avd/avd.go", "avd", "TestDPIAndOrientation",
     '{"hw.initialOrientation", orientation}', '{"hw.omittedOrientation", orientation}'),
    ("CLI create wiring", "internal/cli/commands.go", "cli", "TestBuildCreateRequest",
     'req.Resolution = intPtrOpt(inv, "resolution")', "req.Resolution = nil", "func buildCreateRequest("),
    ("CLI update wiring", "internal/cli/commands.go", "cli", "TestBuildUpdateRequest",
     'req.Resolution = intPtrOpt(inv, "resolution")', "req.Resolution = nil", "func buildUpdateRequest("),
    ("MCP create wiring", "internal/mcp/tools.go", "mcp", "TestToolCalls",
     'a.optInt("resolution")', 'a.optInt("omitted_resolution")',
     'newTool("create_instance",', "return b.Create(ctx, req)"),
    ("MCP update wiring", "internal/mcp/tools.go", "mcp", "TestToolCalls",
     'a.optInt("resolution")', 'a.optInt("omitted_resolution")',
     'newTool("update_instance",', "return b.Update(ctx, i, req)"),
    ("HTTP create wiring", "internal/ui/handlers.go", "ui", "TestCreateUpdateDelete",
     "Resolution: body.Resolution", "Resolution: nil", "func (s *server) handleCreate("),
    ("HTTP update wiring", "internal/ui/handlers.go", "ui", "TestCreateUpdateDelete",
     "Resolution: body.Resolution", "Resolution: nil", "func (s *server) handleUpdate("),
    ("live display bounds", "internal/ui/device.go", "ui", "TestInputUsesLiveDisplayAfterPresetChange",
     "wd, ht = display.Width, display.Height",
     """_ = display
     in, err := s.instanceNow(r.Context(), i)
     if err != nil { return "", err }
     wd, ht = in.Config.Width, in.Config.Height"""),
]


def mutate(name: str, text: str, before: str, after: str, start: str = "", end: str = "\n}") -> str:
    lo, hi = 0, len(text)
    if start:
        if text.count(start) != 1:
            raise ValueError(f"{name}: expected one {start!r}")
        lo = text.index(start) + len(start)
        # A gofmt-formatted top-level function ends with an unindented brace.
        hi = text.find(end, lo)
        if hi == -1:
            raise ValueError(f"{name}: missing {end!r} after {start!r}")
    if text.count(before, lo, hi) != 1:
        raise ValueError(f"{name}: expected one {before!r} in target region")
    pos = text.index(before, lo, hi)
    return text[:pos] + after + text[pos + len(before):]


def run_tests(go: str, package: str, tests: list[str], overlay: Path | None = None):
    command = [go, "test", "-trimpath", "-buildvcs=false", "-ldflags=-buildid=", "-count=1", "-v", "-timeout=45s"]
    if overlay is not None:
        command.extend(["-overlay", str(overlay)])
    command.extend(["./internal/" + package, "-run", "^(" + "|".join(map(re.escape, tests)) + ")$"])
    run = subprocess.run(command, cwd=ROOT, text=True, encoding="utf-8", errors="replace",
                         stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=90)
    verdicts = re.findall(r"^--- (PASS|FAIL|SKIP): (\w+) \(", run.stdout, re.MULTILINE)
    return run, verdicts


def check_baseline(go: str) -> None:
    grouped: dict[str, set[str]] = {}
    for _, _, package, test, *_ in CASES:
        grouped.setdefault(package, set()).add(test)
    for package, names in grouped.items():
        tests = sorted(names)
        run, verdicts = run_tests(go, package, tests)
        if run.returncode or sorted(verdicts) != [("PASS", test) for test in tests]:
            raise RuntimeError(f"baseline expected {package} to pass {tests}:\n{run.stdout}")
        print(f"baseline: {package} ({len(tests)} tests)", flush=True)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go")
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    check_baseline(args.go)
    results = []
    with tempfile.TemporaryDirectory(prefix="resolution-guards-") as directory:
        scratch = Path(directory)
        for n, (name, source, package, test, before, after, *scope) in enumerate(CASES):
            original = ROOT / source
            text = original.read_text("utf-8")
            changed = scratch / f"variant-{n}.go"
            changed.write_text(mutate(name, text, before, after, *scope), "utf-8")
            overlay = scratch / "overlay.json"
            overlay.write_text(json.dumps({"Replace": {str(original): str(changed)}}), "utf-8")
            run, verdicts = run_tests(args.go, package, [test], overlay)
            failures = ("[build failed]", "[setup failed]", "panic:", "fatal error:", "signal: ", "Exception 0x")
            caught = (run.returncode == 1 and verdicts == [("FAIL", test)]
                      and not any(msg in run.stdout for msg in failures))
            results.append({"variant": name, "test": test, "caught": caught, "output": run.stdout})
            print(f"{'caught' if caught else 'MISSED'}: {name}", flush=True)
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(results, ensure_ascii=False, indent=2) + "\n", "utf-8")
    return 0 if all(r["caught"] for r in results) else 1


if __name__ == "__main__":
    raise SystemExit(main())
