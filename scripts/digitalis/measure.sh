#!/usr/bin/env bash
# Re-run the pass tests and latency comparison without rebuilding the runtime.
set -euo pipefail
ulimit -c 0
cd -- "${1:?usage: measure.sh COMPARISON_DIRECTORY}"
for variant in baseline candidate; do
    echo "Testing $variant"
    # An inherited loader search path could select the same runtime for both.
    LD_LIBRARY_PATH="$PWD/$variant/lib" "$variant/bin/berberis_arm64_host_tests" \
        --gtest_filter='*Heavy*:*Lite*:MachineIR*:RegAllocSpillTest.*' | tee "$variant/host-tests.log"
    LD_LIBRARY_PATH="$PWD/$variant/lib" "$variant/bin/context_latency" --dump-ir > "$variant/ir.log"
done
# The candidate links the backend checks into the standard host test binary.
grep -Fq 'MachineIRForwardCopiesTest.KeepZeroExtensionBeforeGeneralReg32Copy' candidate/host-tests.log
grep -Fq 'RegAllocSpillTest.' candidate/host-tests.log
cmp baseline/ir.log candidate/ir.log
echo "Input and output IR match"
for attempt in {1..7}; do
    for variant in baseline candidate; do
        LD_LIBRARY_PATH="$PWD/$variant/lib" "$variant/bin/context_latency"
    done
done | tee latency.log
python3 -B -I - <<'PY'
from pathlib import Path
from statistics import median

rows = [line.split() for line in Path("latency.log").read_text().splitlines()]
if len(rows) != 14 or len({row[2] for row in rows}) != 1:
    raise SystemExit("Incomplete run or inconsistent output instruction counts")
before, after = [median(int(row[0]) for row in rows[i::2]) for i in (0, 1)]
print(f"Median pass time in ns/block: baseline {before}, candidate {after}, speedup {before / after:.2f}x")
PY
