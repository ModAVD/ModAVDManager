#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-or-later
"""Build or verify the checked-in DEX from source; ordinary Go builds need no SDK."""
import argparse
import hashlib
from pathlib import Path
import subprocess
import tempfile

here = Path(__file__).resolve().parent
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('--r8', required=True, type=Path, help='Google Maven com.android.tools:r8:8.3.37')
parser.add_argument('--android-jar', required=True, type=Path, help='Google SDK platform android-28, revision 6, android.jar')
parser.add_argument('--check', action='store_true')
args = parser.parse_args()
for path, checksum in ((args.r8, '59753e70a74f918389cc87f1b7d66b5c0862932559167425708ded159e3de439'),
                       (args.android_jar, 'd20853d289a5161d9cf1c1268d7923076487d4fa68c970b0733e2d5a0ccfc3c5')):
    if hashlib.sha256(path.read_bytes()).hexdigest() != checksum:
        raise SystemExit(f'{path.name} does not match the pinned release')
with tempfile.TemporaryDirectory() as temp:
    subprocess.run(['javac','--release','8','-Xlint:-options','-g:none','-cp',str(args.android_jar),'-d',temp,str(here/'AppLabels.java')],check=True)
    subprocess.run(['java','-cp',str(args.r8),'com.android.tools.r8.D8','--release','--min-api','26','--no-desugaring',
                    '--lib',str(args.android_jar),'--output',temp,str(Path(temp)/'org/modavd/importer/AppLabels.class')],check=True)
    dex=(Path(temp)/'classes.dex').read_bytes()
    if args.check:
        if (here/'classes.dex').read_bytes()!=dex: raise SystemExit('classes.dex is stale')
    else:
        (here/'classes.dex').write_bytes(dex)
    print(f'{len(dex)} bytes, sha256 {hashlib.sha256(dex).hexdigest()}')
