# Compact budgets and results

`DiskCompact` checks for a private disk under the instance locks. A shared
reference or a pending disk swap blocks compaction. Resolve any pending swap
with `modavd disk <i> shared` and detach a shared disk before retrying.

`DiskCompact` validates the host filesystem, instance state, snapshots, backing
metadata, qcow2 header and `qemu-img check` before considering a skip. The check
opens the backing chain. Corruption, a missing backing, cancellation or a failed
check cannot become a successful skip. A leftover scratch image is still removed.

The current live allocation is `allocated-clusters * cluster size`. Host usage
comes from the Windows compressed file size, so sparse holes do not count as
allocated space. Virtual capacity comes from the qcow2 header. These measure
different things. A tiny overlay can inherit data across a large virtual disk.

Compact runs on Windows, on NTFS or ReFS. The Next engine on macOS and Linux
does not offer it.

The estimated saving is `max(0, host usage - live allocation)`, matching disk info.
It omits new qcow2 metadata and does not scan live clusters for zeroes. This is a
cheap estimate, not a promise of the exact saving. Compact skips rewriting when
the estimate is **less than** `max(16 MiB, floor(host usage / 100))`. The absolute
threshold avoids rewriting for a few metadata clusters. The relative threshold
avoids a large rewrite to save less than 1% of its current host usage. Equality
still rewrites. These thresholds are policy choices, not measured I/O costs.

Missing allocation information disables skipping and uses virtual capacity for
the space reservation. Qemu-img 2.12 omits `allocated-clusters` for an empty disk;
its qcow2 report with `total-clusters` identifies that legitimate zero. Counts
that overflow multiplication or the temporary-space reservation are rejected.

Convert and compare retain minimum budgets of 30 and 20 minutes. Beyond those
floors, the budget is five minutes plus the estimated I/O at **1 MiB/s aggregate**.
The working size is the maximum of virtual capacity, live allocation and host
usage for convert. It allows three passes, for reading source and backing and
writing the output. Compare allows two passes over the larger virtual capacity,
including inherited data. This conservative allowance covers large disks and
slow hosts without treating overlay allocation as the entire readable image.
Duration arithmetic saturates instead of wrapping. Unknown virtual capacity
disables the automatic deadline. The caller's context still cancels either
operation, and cancellation and timeout retain their existing error codes.
This does not measure ongoing throughput or guarantee success below 1 MiB/s.
For a 64 GiB disk, the convert budget is about 54.7 hours and compare about
36.5 hours. Large disks therefore effectively do not time out in normal use.
Cancel the operation when you want it to stop. Timeout messages show hours and
minutes for these long budgets, rather than thousands of minutes.

`DiskCompactResult` keeps the existing fields and adds these fields for CLI JSON,
GUI job results and MCP structured output:

| Field | Meaning |
| --- | --- |
| `before_on_disk_bytes` | Host allocation before compact |
| `after_on_disk_bytes` | Host allocation after compact, equal to before on skip |
| `freed_bytes` | Existing nonnegative saving, `max(0, before - after)` |
| `on_disk_delta_bytes` | Signed `after - before`; positive means increased host disk usage |
| `skipped` | Validation completed, but the image was not rewritten |
| `estimated_reclaimable_bytes` | Preflight estimate, omitted when allocation is unknown |
| `reclaim_threshold_bytes` | Minimum estimated saving that qualifies for rewriting |

On Windows, compact holds the original open for shared reads only during conversion
and verification. It flushes the copy before recording its file ID and checking
the guest-visible bytes. It releases the original before replacement. Each
attempt measures the flushed copy and checks both file IDs, sizes, modification
times and links before the atomic rename. A failed flush or measurement leaves
the original intact.

Transient Windows sharing errors use the same bounded, cancellable retry as
other file replacements. If the two files cannot be verified after a failure,
compact returns `compact_image_changed` as the error reason and keeps the copy.
ModAVD flushes the recovery record before publishing it as `.cmp.keep` with
a write-through rename. The marker blocks cleanup, startup, cloning and export
pending [manual verification](../en/cli.md#disk-management). The marker does not certify
that either image contains a healthy Android file system.
CLI and GUI distinguish growth from savings; the GUI job offers cancellation
during a long compact.

Run the repeatable checks with an existing SDK and the pinned local Go toolchain:

```powershell
pwsh -NoProfile -File tests/verify/verify_compact.ps1 -SdkRoot C:\ModAVD\sdk -TestRoot C:\compact-check -Go C:\Go\bin\go.exe
```

Run the command from the repository root. Replace the sample paths with the
SDK directory, a dedicated test directory and the Go executable for the version
pinned in [go.mod](../../go.mod).

The script copies only qemu-img and its sibling DLLs into its own test SDK. Tests
create independent roots and images, without starting an emulator or adb. The real
fixture preserves inherited backing data and overridden data, forces a useful
rewrite with 32 MiB of unreferenced trailing storage, then verifies that a repeat
skips rewriting. It checks complete guest-visible bytes, backing depth and bytes,
Windows file identity, missing backing and corrupt refcounts. The existing
integration fixture also receives reclaimable storage and asserts a real rewrite,
so the backing-data test keeps its convert/check/compare coverage.

The script also runs `verify_compact_process.py`. A Go file overlay scales only
the budget calculation to three seconds, then exercises timeout classification,
scratch cleanup, lock release and original-image protection through the complete
compact pipeline. Independent fault injections must be caught by test failures:
duration overflow, lost cancellation, lost growth reporting and disabled skipping.
Another file overlay grows the temporary image as the flush completes, then
checks that the result reports that allocation. Measuring before the flush makes
this check fail.

Before applying any overlays, the verifier runs each selected baseline and saves
its output in `process-checks/*-baseline.log` under the test root. All baselines
must pass. For `scaled-deadline`, the baseline runs the `convert` and `compare`
subtests of `TestCompactBudgetControlledTimeout` with a three-second timeout.
The overlay then runs both stages of `TestCompactBudgetShortDeadline`, which
the ordinary Go test run skips.

Each overlay must produce the expected results for the named test and its
selected subtests. A fault counts as detected only when the intended assertion
fails and the other selected subtests pass. Missing or skipped tests, build
errors and process timeouts fail verification.

Run the verifier's Python tests offline from the repository root without Go or
an SDK.

```powershell
python -B -I -X utf8 tests/verify/test_verify_compact_process.py
```
