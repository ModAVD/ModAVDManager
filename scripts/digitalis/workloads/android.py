"""Measure five CPU scenarios on an isolated x86_64 Android 37 emulator."""
import argparse
import hashlib
import json
from pathlib import Path
import re
from statistics import geometric_mean, mean, median
import subprocess

ARCH = ("aarch64", "x86_64")
SCENES = ("deflate", "inflate", "fnmatch", "varint", "bfs")
WARMUP = 2
TRIALS = 10
BRIDGES = {"digitalis": "libberberis_arm64.so", "google": "libndk_translation.so"}


def parse(text):
    lines = text.splitlines()
    if len(lines) != TRIALS:
        raise ValueError(f"wanted {TRIALS} trials, got {len(lines)}")
    rows = []
    for t, line in enumerate(lines):
        if not re.fullmatch(rf"trial {t}( [0-9]+){{10}}", line):
            raise ValueError(f"unexpected trial {t}: {line!r}")
        row = list(map(int, line.split()[2:]))
        if not all(row[:len(SCENES)]):
            raise ValueError(f"zero elapsed time for trial {t}")
        rows.append(row)
    return rows


def checks(run):
    return [row[len(SCENES):] for row in run]


def valid_row(row):
    n = len(SCENES)
    return (isinstance(row, list) and len(row) == 2 * n
            and all(type(v) is int for v in row)
            and min(row[:n]) > 0 and all(0 <= v < 1 << 32 for v in row[n:]))


def summarize(samples):
    if set(samples) != set(ARCH) or not samples["x86_64"] or len(samples["aarch64"]) != len(samples["x86_64"]):
        raise ValueError("expected paired results for both architectures")
    reference = None
    for arch in ARCH:
        for i, run in enumerate(samples[arch]):
            if not isinstance(run, list) or len(run) != TRIALS or not all(map(valid_row, run)):
                raise ValueError(f"{arch} process {i}: invalid measurements")
            if reference is None:
                reference = checks(run)
            if checks(run) != reference:
                raise ValueError(f"{arch} process {i}: output mismatch, including warmups")
    summary = {}
    for i, scene in enumerate(SCENES):
        times = {a: [r[i] for run in samples[a] for r in run[WARMUP:]] for a in ARCH}
        ns = {a: mean(times[a]) for a in ARCH}
        ratio = ns["x86_64"] / ns["aarch64"]
        summary[scene] = dict(mean_ns=ns, median_ns={a: median(times[a]) for a in ARCH},
                              arm_over_native=ratio)
    return summary


def measure(adb, bin_dir, processes, expected_bridge=None, translator="digitalis"):
    props = {key: adb("shell", "getprop", key) for key in (
        "ro.product.cpu.abi", "ro.product.cpu.abilist64", "ro.dalvik.vm.native.bridge",
        "ro.build.version.sdk", "ro.build.fingerprint", "ro.berberis.version")}
    if (props["ro.product.cpu.abi"] != "x86_64"
            or "arm64-v8a" not in props["ro.product.cpu.abilist64"].split(",")
            or props["ro.dalvik.vm.native.bridge"] != BRIDGES[translator]
            or props["ro.build.version.sdk"] != "37"):
        raise ValueError(f"expected API 37 x86_64 with {translator}")
    bridge = adb("shell", "sha256sum", "/system/lib64/" + BRIDGES[translator]).split()[0]
    if not re.fullmatch(r"[a-f0-9]{64}", bridge):
        raise ValueError("missing native bridge digest")
    if expected_bridge and hashlib.sha256(expected_bridge.read_bytes()).hexdigest() != bridge:
        raise ValueError("emulator is running a different native bridge")
    binaries = {a: bin_dir / ("mix-" + a) for a in ARCH}
    digests = {}
    for arch, machine in zip(ARCH, (183, 62)):
        data = binaries[arch].read_bytes()
        if data[:6] != b"\x7fELF\x02\x01" or data[18:20] != machine.to_bytes(2, "little"):
            raise ValueError(f"unexpected ELF architecture for {arch}")
        digests[arch] = hashlib.sha256(data).hexdigest()

    tmp = adb("shell", "mktemp", "-d", "/data/local/tmp/cpumix.XXXXXX")
    if not re.fullmatch(r"/data/local/tmp/cpumix\.[a-zA-Z0-9]{6}", tmp):
        raise ValueError("invalid temporary directory")
    remote = {a: tmp + "/" + path.name for a, path in binaries.items()}
    samples = {a: [] for a in ARCH}
    try:
        adb("push", *binaries.values(), tmp + "/")
        adb("shell", "chmod", "700", *remote.values())
        for a, path in remote.items():
            if adb("shell", "sha256sum", path).split()[0] != digests[a]:
                raise ValueError(f"push verification failed for {a}")
        for pair in range(processes):
            for a in ARCH if pair % 2 == 0 else reversed(ARCH):
                samples[a].append(parse(adb("shell", remote[a])))
    finally:
        adb("shell", "rm", "-f", *remote.values())
        adb("shell", "rmdir", tmp)
    return report(props, bridge, digests, samples)


def report(guest, bridge, digests, samples):
    # Keep individual measurements. A pooled run must be recomputed from
    # elapsed times, never by taking the mean of the reported percentages.
    summary = summarize(samples)
    columns = [s + suffix for suffix in ("_ns", "_check") for s in SCENES]
    return dict(guest=guest, bridge_sha256=bridge, sha256=digests, warmup=WARMUP, columns=columns,
                samples=samples, summary=summary, arm_over_native_geomean=geometric_mean(
                    scene["arm_over_native"] for scene in summary.values()))


def duplicate_inputs(paths):
    # stat follows symlinks and also catches multiple names for one inode.
    return len({(s.st_dev, s.st_ino) for s in map(Path.stat, paths)}) != len(paths)


def pool(runs):
    first = runs[0]
    if not re.fullmatch(r"[a-f0-9]{64}", first["bridge_sha256"]):
        raise ValueError("invalid bridge digest")
    combined = {a: [] for a in ARCH}
    counts = []
    for run in runs:
        if "processes_per_input_per_abi" in run:
            raise ValueError("--merge accepts raw results only")
        if any(first[k] != run[k] for k in ("guest", "sha256", "bridge_sha256")):
            raise ValueError("different guest, binaries or bridge in one group")
        raw = run["samples"]
        if set(raw) != set(ARCH) or not raw[ARCH[0]] or len(raw[ARCH[0]]) != len(raw[ARCH[1]]):
            raise ValueError("incomplete process pair within a run")
        counts.append(len(raw[ARCH[0]]))
        for arch in ARCH:
            combined[arch].extend(raw[arch])
    result = report(first["guest"], first["bridge_sha256"], first["sha256"], combined)
    if any(run[k] != result[k] for run in runs for k in ("columns", "warmup")):
        raise ValueError("unexpected columns or warmup policy")
    result["processes_per_input_per_abi"] = counts
    return result


def compare(result, baseline):
    guest = result["guest"].copy()
    original = baseline["guest"].copy()
    key = "ro.dalvik.vm.native.bridge"
    if guest.get(key) == BRIDGES["digitalis"] and original.get(key) == BRIDGES["google"]:
        del guest[key], original[key]
    if guest != original or any(result[k] != baseline[k] for k in ("columns", "sha256", "warmup")):
        raise ValueError("different guest, binaries, workloads or warmup policy")
    if checks(result["samples"]["x86_64"][0]) != checks(baseline["samples"]["x86_64"][0]):
        raise ValueError("output changed since baseline")
    before = summarize(baseline["samples"])
    for name, scene in result["summary"].items():
        for arch in ARCH:
            scene[arch + "_speedup"] = before[name]["mean_ns"][arch] / scene["mean_ns"][arch]
    for arch in ARCH:
        result[arch + "_speedup_geomean"] = geometric_mean(
            s[arch + "_speedup"] for s in result["summary"].values())


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--adb", default="adb")
    p.add_argument("-P", type=int)
    p.add_argument("-s")
    mode = p.add_mutually_exclusive_group(required=True)
    mode.add_argument("--bin-dir", type=Path)
    mode.add_argument("--merge", type=Path, nargs="+", help="pool JSON measurements of one build offline")
    p.add_argument("--processes", type=int, default=5)
    p.add_argument("--output", type=Path, required=True)
    p.add_argument("--baseline", type=Path)
    p.add_argument("--translator", choices=BRIDGES)
    p.add_argument("--bridge", type=Path, help="check the installed library against this built .so")
    args = p.parse_args()
    if args.merge:
        if any(value is not None for value in (args.P, args.s, args.bridge, args.translator)):
            p.error("--merge reads existing results without a device or bridge")
        if duplicate_inputs(args.merge):
            p.error("a result file was listed twice")
    elif (args.P is None or not 1024 <= args.P <= 65535 or args.P == 5037
          or not re.fullmatch(r"(?:emulator-|127\.0\.0\.1:)[0-9]{4,5}", args.s or "")):
        p.error("specify a private adb port and emulator serial")
    if args.processes < 1:
        p.error("at least one process per ABI is required")
    if args.output.exists():
        p.error("choose a new output file to keep previous results")

    def adb(*cmd):
        return subprocess.check_output([args.adb, "-H", "127.0.0.1", "-P", str(args.P),
                                        "-s", args.s, *cmd], text=True, timeout=120).strip()

    baseline = json.loads(args.baseline.read_text()) if args.baseline else None
    if args.merge:
        result = pool([json.loads(path.read_text()) for path in args.merge])
    else:
        result = measure(adb, args.bin_dir, args.processes, args.bridge, args.translator or "digitalis")
    if baseline is not None:
        compare(result, baseline)
    with args.output.open("x") as out:
        json.dump(result, out, indent=2)
        out.write("\n")
    print("scene      ARM64 ns    x64 ns    ARM/x64" + ("  ARM gain    x64 gain" if baseline else ""))
    for name, scene in result["summary"].items():
        ns = scene["mean_ns"]
        line = f"{name:<9} {ns['aarch64']:>9.0f} {ns['x86_64']:>9.0f} {scene['arm_over_native']:>10.2%}"
        if baseline:
            line += f" {scene['aarch64_speedup']-1:>+9.2%} {scene['x86_64_speedup']-1:>+10.2%}"
        print(line)
    print(f"geomean                       {result['arm_over_native_geomean']:>10.2%}", end="")
    if baseline:
        print(f" {result['aarch64_speedup_geomean']-1:>+9.2%} {result['x86_64_speedup_geomean']-1:>+10.2%}", end="")
    print()


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, IndexError, TypeError, subprocess.SubprocessError) as e:
        raise SystemExit(str(e))
