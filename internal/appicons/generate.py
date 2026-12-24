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
parser.add_argument('--d8', required=True, type=Path, help='Google SDK build-tools 36.1.0, lib/d8.jar')
parser.add_argument('--android-jar', required=True, type=Path, help='Google SDK platform android-36, android.jar')
parser.add_argument('--check', action='store_true')
args = parser.parse_args()
for path, checksum in ((args.d8, 'e0c2803fbf9a1258051c3202daad46a2e00f33a0eb91258ac9fd373df0a832ce'),
                       (args.android_jar, 'd9eb9da824d9e247a352f570f01e1169e725b2954bca9e283a71786c59b59f9a')):
    if hashlib.sha256(path.read_bytes()).hexdigest() != checksum:
        raise SystemExit(f'{path.name} does not match the pinned release')
with tempfile.TemporaryDirectory() as temp:
    subprocess.run(['javac','--release','8','-Xlint:-options','-g:none','-cp',str(args.android_jar),'-d',temp,str(here/'AppIcons.java')],check=True)
    classes = sorted(str(path) for path in Path(temp).rglob('*.class'))
    subprocess.run(['java','-cp',str(args.d8),'com.android.tools.r8.D8','--release','--min-api','26','--no-desugaring',
                    '--lib',str(args.android_jar),'--output',temp,*classes],check=True)
    dex=(Path(temp)/'classes.dex').read_bytes()
    if args.check:
        if (here/'classes.dex').read_bytes()!=dex: raise SystemExit('classes.dex is stale')
    else:
        (here/'classes.dex').write_bytes(dex)
    print(f'{len(dex)} bytes, sha256 {hashlib.sha256(dex).hexdigest()}')
