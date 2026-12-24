#!/usr/bin/env python3
"""Measure identical Linux ELF workloads in stock, candidate, and native runs."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import resource
from statistics import median
import subprocess

ROOT = Path(__file__).resolve().parent
NAMES = ("hdr", "alpha", "rgb565", "fp32", "fma", "integer")
RUNNER = "berberis_program_runner_arm64"
EXPECTED = [list(map(int, line.split())) for line in (ROOT / "reference.txt").read_text().splitlines()]


def parse(text):
    rows = []
    for i, line in enumerate(text.splitlines()):
        row = list(map(int, line.split()))
        if len(row) != 13 or row[0] != i or min(row[1:7]) <= 0:
            raise ValueError(f"invalid trial {i}: {line}")
        if row[7:] != EXPECTED[i % 10]:
            raise ValueError(f"trial {i}: checksum mismatch, got {row[7:]}")
        rows.append(row)
    if len(rows) != 30:
        raise ValueError(f"expected 30 trials, got {len(rows)}")
    return rows


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("work", type=Path, help="comparison directory printed by build.sh")
    parser.add_argument("--runs", type=int, default=7)
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    if args.runs < 1:
        parser.error("runs must be positive")
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    env = {k: v for k, v in os.environ.items()
           if not k.startswith("BERBERIS_") and k not in ("LD_PRELOAD", "LD_LIBRARY_PATH")}
    work = args.work.resolve()
    builds = {"stock": work / "baseline", "candidate": work / "candidate"}
    native = work / "workloads/cpu-x86_64"
    guest = work / "workloads/cpu-aarch64"
    commands = {"native": [native]}
    hashes = {"native": digest(native), "guest": digest(guest)}
    for name, root in builds.items():
        runner = root / "bin" / RUNNER
        commands[name] = [runner, guest]
        hashes[name] = digest(root / "lib/libberberis_arm64.so")
        hashes[name + "_runner"] = digest(runner)
    if hashes["stock"] == hashes["candidate"]:
        raise ValueError("baseline and candidate have identical runtime libraries")
    samples = {name: [] for name in commands}
    for i in range(args.runs):
        # Rotate the order so no version is always last.
        order = list(commands)
        index = i % len(order)
        for name in order[index:] + order[:index]:
            proc_env = env.copy()
            if name in builds:
                proc_env["LD_LIBRARY_PATH"] = str(builds[name] / "lib")
            text = subprocess.check_output(commands[name], env=proc_env, text=True, timeout=25)
            samples[name].append(parse(text))
    result = {}
    print("task      native_ns    stock_ns   stock/x64   candidate_ns  cand/x64   vs_stock")
    for i, workload in enumerate(NAMES, 1):
        times = {name: median(median(row[i] for row in run[10:]) for run in runs)
                 for name, runs in samples.items()}
        ratios = {name: times["native"]/times[name] for name in builds}
        result[workload] = dict(median_ns=times, throughput_ratio=ratios)
        gain = times["stock"] / times["candidate"] - 1
        result[workload]["throughput_gain"] = gain
        print(f"{workload:8s} {times['native']:10.1f} {times['stock']:11.1f} {ratios['stock']:10.2%}"
              f" {times['candidate']:14.1f} {ratios['candidate']:9.2%} {gain:+10.2%}")
    data = dict(columns=["trial"] + [n + s for s in ("_ns", "_hash") for n in NAMES],
                warmup=10, runs=args.runs, cpu_affinity=sorted(os.sched_getaffinity(0)),
                sha256=hashes, results=result, samples=samples)
    output = args.output or work / "comparison.json"
    output.write_text(json.dumps(data, indent=2) + "\n")


if __name__ == "__main__":
    main()
