# ART cache and data disk derivation on macOS and Linux

[简体中文](README.md) | **English**

Apple Silicon Macs with cgo enabled and Linux x86_64 share the cache, leases, eviction, and sparse disk copy. The package puts system compilation artifacts from a disposable Android environment into a fresh ext4 data disk, caches a read-only baseline and derives an independent writable file for each instance. Manager does not yet call this package when creating instances. Existing instances, first boot and cloning keep their current behavior.

The built-in Android file filter remains limited to API 35, ARM64, and initialization version 1. The Linux host tests use this same synthetic input. A Next x86_64 image needs its own validated guest profile.

## Calling the package

1. The caller supplies a trusted private working directory, a verified signed core, a separate 32-byte secret for each workspace and a `Donor` callback. Keep the secret outside the cache. Only use compatible unencrypted images. Leave the image's encryption settings intact.
2. [Android](android.go) requires both `libexec/modavd/mke2fs` and `libexec/modavd/e2fsck` in the core. It returns `nil` for missing tools, an invalid secret or a missing callback. The caller verifies tool provenance and signatures and decides whether to use regular initialization.
3. [Open](cache.go) creates `.bases/` in the working directory. `Acquire` looks up a baseline by API, ABI, core manifest digest, system archive digest, initialization version and disk capacity. It builds on first use. Even on a cache hit it recomputes the disk digest and calls `Guest.Audit`.
4. Call [Lease.Derive](cache.go) on the private directory for a new instance, specifying how many bytes to reserve. Call `Lease.Close` when done. [Collect](gc.go) removes obsolete initialization versions first and then retains the requested number of recently used entries. It skips busy, unknown and changed entries.

## Isolation and disk handling

- `Donor` must perform the first boot, ART compilation and export in a disposable environment and confirm its shutdown before reporting success. The package does not start an emulator or read existing user instances. The caller must trust the source image.
- The Android adapter supports API 35, arm64-v8a and initialization version 1. It accepts paired dex and vdex files for the Settings app under system paths in a tar stream. It checks the ELF architecture and VDEX marker and limits exports to 256 MiB total and 96 MiB per file. It rebuilds filenames and attributes, formats a fresh sparse disk as ext4, clears the filesystem UUID and runs a read-only check.
- HMAC-SHA256 binds the baseline key to the disk digest after shutdown. The audit also checks the ext4 superblock. Isolation relies on a trusted callback, trusted tools and a protected secret. A JSON receipt alone cannot establish isolation.
- Each baseline contains only a read-only disk and receipt. Builds and eviction take exclusive locks. Cache hits take shared locks. The first builder holds its exclusive lock until the lease closes.
- On the same APFS volume, derivation prefers `fclonefileat`. Ordinary copying is allowed only across volumes, on non-APFS filesystems or when cloning returns `EXDEV` or `ENOTSUP`. Before copying, the package checks that the destination has space for the full logical size and the reserve. It checks the digest again before publication and refuses to overwrite an existing `userdata-qemu.img`.
- [macOS](../../macos/baseline_darwin.go) checks the volumes of both open descriptors and handles APFS cloning and exclusive rename. [Linux](../../linux/move_linux.go) uses sparse copy and `renameat2(RENAME_NOREPLACE)`. If the filesystem lacks atomic no-replace support, publication fails and leaves the destination intact.

## Tests

```sh
go test -race -count=1 ./internal/posix/baseline
```

The default tests use synthetic disks and compiler output to exercise sparse copy, concurrency, eviction, isolation, and no-replace checks. APFS hosts also exercise real cloning. Set `MODAVD_TEST_E2FSPROGS` to a trusted temporary build containing `misc/mke2fs`, `e2fsck/e2fsck` and `debugfs/debugfs` to also run `TestAndroidExt4` for formatting and file readback. These tests do not boot Android or measure first boot time.
