# Experimental ART cache on macOS and Linux

[简体中文](README.md) | **English**

This draft uses synthetic Settings artifacts to exercise the cache, eviction and disk derivation. The output is an independent raw ext4 image. Manager uses qcow2 overlays. Instance creation, first boot and cloning do not call this package, and existing instances never read the cache.

## Calling the package

1. Supply a private workspace, a verified signed core, a distinct 32-byte workspace secret and a `Donor` callback. Keep the secret outside the cache. Use compatible unencrypted images and preserve the image's original encryption settings.
2. [Android](android.go) returns `(Guest, error)`. Invalid configuration, missing tools, permission errors and linked paths have separate errors. Parent aliases such as `/var` on macOS are allowed. The core and its `libexec/modavd/mke2fs` and `libexec/modavd/e2fsck` tools must stay at their verified paths. The caller confirms tool provenance and signatures and decides whether to use ordinary initialization when tools are unavailable.
3. [Open](cache.go) creates `.bases/`. `Acquire` uses API, ABI, core manifest, system image digest, initialization version and capacity as the key. All callers reacquire shared locks after a build. Only the returning builder may reuse its audit when file identity, change time, size and receipt still match. Subsequent cache hits recompute the digest and call `Guest.Audit`.
4. Pass the private directory of a new instance and the byte reserve to [Lease.Derive](cache.go). Call `Lease.Close` afterwards. [Collect](gc.go) removes obsolete versions first, then keeps the requested number of recently used entries. It continues after individual failures and returns the combined error.

## Data boundaries

- `Donor` owns startup, compilation, export and verified shutdown of a disposable environment. The package has no emulator launcher and does not inspect live accounts, GSF or Android IDs. The caller guarantees provenance and shutdown.
- The generic cache accepts different ABIs. The Android adapter accepts only system Settings apps for API 35, arm64-v8a and initialization version 1. It checks paired dex and vdex files, ELF architecture, VDEX markers, paths and lengths. Limits are 96 MiB per file and 256 MiB per export. Common PAX metadata such as timestamps is allowed. Output attributes are rebuilt and unknown extensions and guest xattrs are rejected. The adapter does not generate or verify the SELinux labels Android needs. Boot and reuse on Android 35 remain unverified.
- A read-only check follows formatting of the new sparse ext4 image. Tool timeouts, cancellation and local I/O failures retain their error types. HMAC-SHA256 binds the key to the disk digest. `Audit` verifies that binding and the superblock. The receipt cannot establish shutdown or completed guest initialization.
- On one local APFS volume, prefer [macOS cloning](../../macos/baseline_darwin.go). Use sparse copy across volumes, when cloning is unavailable or on `EXDEV`, `ENOTSUP` or `EOPNOTSUPP`. Estimate space from allocated bytes, skip zero pages in 4 KiB units and check the reserve again after copying. Reject existing paths before work, verify the destination digest, and publish with an atomic no-replace rename on [macOS](../../macos/move_darwin.go) or [Linux](../../linux/move_linux.go).
- After an interruption between publication and read-only sealing, the next request must revalidate the disk and receipt under an exclusive lock. Collection only reclaims recognizable idle staging trees and empty locks by key. Unknown directories, links and potentially live donor directories remain untouched.

## Tests

```sh
go test -race -count=1 ./internal/posix/baseline
```

The default suite uses synthetic disks and also checks real cloning on APFS. The [dedicated Linux check](../../../.github/workflows/baseline-ext4.yml) builds pinned e2fsprogs, sets `MODAVD_TEST_E2FSPROGS` and runs `TestAndroidExt4`. To run it locally, point this variable at a trusted build containing `misc/mke2fs`, `e2fsck/e2fsck` and `debugfs/debugfs`. The test checks the directory tree and uses `debugfs stat` to verify mode `0644` and UID and GID `1000` for both files. It reads the files back and compares them byte for byte. It skips when the variable is unset.

Integration still needs a qcow2 design, verified SELinux labels and guest profiles, and real Android 35 measurements of boot, identity isolation and load time.
