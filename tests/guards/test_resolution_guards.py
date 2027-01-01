"""Check resolution regressions with Go source overlays, without editing the checkout.

python tests/guards/test_resolution_guards.py --go <go.exe> --out <result.json>
All named tests must pass without overlays first. Each variant must then
compile and fail its named behavior test at the expected assertions.
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import re
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
# name, source, package, test, before, after, optional start and end markers.
# Scope repeated expressions to one operation, even when the test exercises both.
CASES = [
    ("new default", "internal/avd/avd.go", "avd", "TestResolutionCreateSwitchAndReboot",
     "DefaultResolution = 1080", "DefaultResolution = 720"),
    ("1080 density", "internal/avd/avd.go", "avd", "TestResolutionCreateSwitchAndReboot",
     "width, height, density = 1920, 1080, 280", "width, height, density = 1920, 1080, 240"),
    ("portrait recognition", "internal/avd/avd.go", "avd", "TestResolutionLegacy",
     "return DisplaySize{max(w, h), min(w, h)}", "return DisplaySize{w, h}"),
    ("orientation fallback", "internal/avd/avd.go", "avd", "TestDPIAndOrientation",
     "if h > w {", "if false && h > w {", "func orientationFor("),
    ("portrait canvas", "internal/avd/avd.go", "avd", "TestResolutionCreateSwitchAndReboot",
     "if h > w {", "if false && h > w {", "func displayChanges("),
    ("update persistence", "internal/avd/avd.go", "avd", "TestResolutionCreateSwitchAndReboot",
     "changes = append(changes, displayChanges(in.Config, res, orientation, dpi, opt.Size)...)", "_, _, _ = res, orientation, dpi"),
    ("pre-boot preset", "internal/avd/avd.go", "avd", "TestResolutionCreateSwitchAndReboot",
     "displayChanges(cfg, resolutionFor(cfg), \"\", dpi, nil)", "displayChanges(cfg, 720, \"\", dpi, nil)"),
    ("pre-boot dpi", "internal/avd/avd.go", "avd", "TestDPIAndOrientation",
     "changes := DisplayChanges(cfg, dpi)", "changes := DisplayChanges(cfg, 0)"),
    ("orientation key", "internal/avd/avd.go", "avd", "TestDPIAndOrientation",
     '{"hw.initialOrientation", orientation}', '{"hw.omittedOrientation", orientation}'),
    ("CLI create wiring", "internal/cli/commands.go", "cli", "TestBuildCreateRequest",
     "req.Resolution, req.Size, err = resolutionOpt(inv)", "req.Resolution = nil", "func buildCreateRequest("),
    ("CLI update wiring", "internal/cli/commands.go", "cli", "TestBuildUpdateRequest",
     "req.Resolution, req.Size, err = resolutionOpt(inv)", "req.Resolution = nil", "func buildUpdateRequest("),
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


# Several mutations fail the same test, sometimes with the same message.
# Check each failing subtest and its diagnostic, ignoring line numbers, addresses
# and the order in which Go iterates over the orientation cases.
PRESETS = [f"/{preset}/portrait={portrait}" for preset in (0, 1080, 720) for portrait in ("false", "true")]


def density_failure(subtest: str) -> str:
    size = "1080 1920" if subtest.endswith("true") else "1920 1080"
    return re.escape(f"display = [{size} 240], want [{size} 280]")


def missing_resolution(prefix: str, suffix: str = ""):
    # For "update requests" only the first request should have a resolution.
    return [("", re.escape(prefix) + r"\{(?:(?!\} \{).)*\bResolution:<nil>(?=[ }]).*\}" + suffix)]


def rejected_tap(x: int, y: int, size: str) -> str:
    return (r'POST /api/instances/3/input: status 400, want 200; body .*"code":"invalid_argument".*'
            + re.escape(f"({x}, {y})") + ".*" + size + ".*")


# Source of the assertion and (subtest suffix, expected message) pairs.
FAILURES = {
    "new default": ("resolution", [(s, "resolution = 720") for s in PRESETS if s.startswith("/0/")]),
    "1080 density": ("resolution", [(s, density_failure(s)) for s in PRESETS]),
    "portrait recognition": ("resolution", [
        ("/portrait_1080", re.escape("display = [720 1280 240], want [1080 1920 280]")),
        ("/custom", re.escape("display = [720 1280 240], want [1440 2560 280]")),
    ]),
    "orientation fallback": ("resolution", [
        ("", re.escape(r'"hw.lcd.width=720\nhw.lcd.height=1280\n": landscape')),
        ("", re.escape(r'"hw.initialOrientation=natural\nhw.lcd.width=720\nhw.lcd.height=1280\n": landscape')),
    ]),
    "portrait canvas": ("resolution", [
        (s, re.escape("display = [1280 720 240], want [720 1280 240]" if s.startswith("/720/")
                      else "display = [1920 1080 280], want [1080 1920 280]"))
        for s in PRESETS if s.endswith("true")
    ]),
    "update persistence": ("resolution", [
        (s, "resolution = 720" if s.startswith("/720/") else "resolution = 1080") for s in PRESETS
    ]),
    "pre-boot preset": ("resolution", [(s, "resolution = 720") for s in PRESETS]),
    "pre-boot dpi": ("resolution", [("", r'hw\.lcd\.density = "280"')]),
    "orientation key": ("resolution", [("", "create: 320 landscape")]),
    "CLI create wiring": ("args", missing_resolution("all options: ")),
    # Dropping the only option makes the CLI reject the empty request.
    "CLI update wiring": ("args", missing_resolution("resolution alone: ", r" 没有要改的内容：.*--resolution.*")),
    "MCP create wiring": ("mcp", missing_resolution("create request ")),
    "MCP update wiring": ("mcp", missing_resolution("update request ")),
    "HTTP create wiring": ("http", missing_resolution("create request ")),
    "HTTP update wiring": ("http", missing_resolution("update requests [", r"\]")),
    "live display bounds": ("device", [
        ("/[1920_1080]", rejected_tap(1919, 1079, "720×1280")),
        ("/[1280_720]", r"POST /api/instances/3/input: status 200, want 400; body \{\}"),
        ("/[1080_1920]", rejected_tap(1079, 1919, "720×1280")),
        ("/[720_1280]", rejected_tap(719, 1279, "1920×1080")),
    ]),
}


def caught(name, test, run, verdicts) -> bool:
    if run.returncode != 1 or verdicts != [("FAIL", test)]:
        return False
    failures = ("[build failed]", "[setup failed]", "panic:", "fatal error:", "signal: ", "Exception 0x", "--- SKIP:")
    if any(msg in run.stdout for msg in failures):
        return False
    source, expected = FAILURES[name]
    failed = re.findall(r"^[ \t]*--- FAIL: (\S+) \(", run.stdout, re.MULTILINE)
    if sorted(failed) != sorted({test} | {test + suffix for suffix, _ in expected}):
        return False
    pending = expected.copy()
    current = None
    for line in run.stdout.splitlines():
        if line.startswith(("go: failed ", "go: error ", "exit status ", "*** Test killed")):
            return False
        if heading := re.match(r"=== (?:RUN|CONT|NAME)\s+(\S+)", line):
            current = heading[1]
        elif log := re.match(r"\s+(\S+\.go):\d+: (.*)", line):
            if log[1] != source + "_test.go":
                return False
            for suffix, pattern in pending:
                if current == test + suffix and re.fullmatch(pattern, log[2]):
                    pending.remove((suffix, pattern))
                    break
            else:
                return False
    return not pending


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
            ok = caught(name, test, run, verdicts)
            results.append({"variant": name, "test": test, "caught": ok, "output": run.stdout})
            print(f"{'caught' if ok else 'MISSED'}: {name}", flush=True)
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(results, ensure_ascii=False, indent=2) + "\n", "utf-8")
    return 0 if all(r["caught"] for r in results) else 1


if __name__ == "__main__":
    raise SystemExit(main())
