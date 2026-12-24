#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-or-later
"""Rebuild or check the embedded Android 17 policy helper with JDK 21 and D8."""
import argparse
import hashlib
from pathlib import Path
import subprocess
import tempfile

here = Path(__file__).resolve().parent
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--r8", type=Path, required=True,
                    help="https://dl.google.com/dl/android/maven2/com/android/tools/r8/8.3.37/r8-8.3.37.jar")
parser.add_argument("--check", action="store_true")
args = parser.parse_args()
if hashlib.sha256(args.r8.read_bytes()).hexdigest() != "59753e70a74f918389cc87f1b7d66b5c0862932559167425708ded159e3de439":
    raise SystemExit("Expected Google R8 8.3.37")
with tempfile.TemporaryDirectory() as temp:
    subprocess.run(["javac", "--release", "8", "-Xlint:-options", "-g:none", "-d", temp,
                    here / "DataAlerts.java", here / "DataAlertsTest.java"], check=True)
    subprocess.run(["java", "-ea", "-cp", temp, "org.modavd.net.DataAlertsTest"], check=True)
    subprocess.run(["java", "-cp", args.r8, "com.android.tools.r8.D8", "--release",
                    "--min-api", "34", "--no-desugaring", "--output", temp,
                    Path(temp) / "org/modavd/net/DataAlerts.class"], check=True)
    dex = (Path(temp) / "classes.dex").read_bytes()
    target = here / "classes.dex"
    if args.check:
        if target.read_bytes() != dex:
            raise SystemExit("classes.dex is stale")
    else:
        target.write_bytes(dex)
    print(f"{len(dex)} bytes, sha256 {hashlib.sha256(dex).hexdigest()}")
