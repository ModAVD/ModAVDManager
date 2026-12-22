# Engine selection policy

[Simplified Chinese](README.md) | **English**

Decide host support, explicit creation, default creation and stored metadata separately. The target policy is shown below.

| Host | Can run | Can create | Creation when the engine is omitted |
| --- | --- | --- | --- |
| Windows x64 | Classic, Next | Next | Next |
| Linux x64 | Next | Next | Next |
| macOS on Apple silicon | Next | Next | Next |

The preview switch allows explicit selection of preview-only engines. It never promotes one to the default. The word Preview in a Google package name has no effect on Manager policy. Report missing components for the selected engine without falling back. A missing engine key on an existing instance means Classic. Unknown values cannot boot. The Mac path neither migrates old disks nor treats an unmarked instance as Next. Listing, diagnosing and stopping existing Next instances work with the switch off.

## Apple silicon headless baseline

Sections A3, B1 and B2 of the [N0a results](https://github.com/ModAVD/ModAVD/blob/71cecfa216a707f1c2375686101a4d5d73c19ac1/docs/macos/ModAVD-macOS-Next-Checks.md) document the following constraints.

- N11 uses Google's `emulators;17204250` (37.1.11) with the regular 37.3.10 SDK tools. The guest runs Android 17, API 37.0, Google Play, `arm64-v8a` with HVF. Check that the actual child is `bin/qemu-system-aarch64` before claiming a running instance.
- Start with `-no-window -no-snapshot -accel on -gpu host -no-metrics`, authenticated gRPC and `ANDROID_EMU_ENABLE_CRASH_REPORTING=0`. The official launcher rejects `-no-qt`. The expected named shared memory was absent with `-share-vid`. Omit both options. The engine may still contact update or feature services.
- For P37, **8/8/7/7** means catalog revision, XML revision after SDK Manager installation, archived properties revision and installed properties revision, in order. The original r08 ZIP contains no `package.xml`. Accept only the verified P37 combination. Preserve Google's properties and strict matching for all other images.

The [production dependency and AST checks](../../scripts/archcheck/README.en.md) cover native Darwin arm64 cgo files. Verify cold boot separately on physical hardware.

## Running locally on macOS

In a portable test root, `sdk/emulator` supplies SDK tools and its sibling `sdk/engine-next` supplies the launcher, acceleration check and QEMU. Nesting breaks Google's resource signature. A native workspace uses `WithProgram` to bind the same sibling directories outside the workspace. Only platform tools and system images live in its SDK. Restore missing programs from the pinned archives. The command `components fetch --engine next` installs only adb and P37.

`create` initializes the guest headlessly, syncs and stops it. `start` defaults to headless and rejects `--window`. Every boot pins directory identities, program and ports before moving through `intent`, `launching`, `bound` and `ready`. Both private ADB servers must identify the same guest. Android and the package manager must be ready. Repeat `start` after a timeout to adopt that boot. Native workspaces skip the detached watcher because it receives only a root path. After a guest-only reboot, run `start` again.

`stop` verifies ownership, runs `sync` on the script server, rechecks the boot ID and records `draining` before sending `emu kill`. It releases the lease only after the launcher, QEMU, registration, lock and all three instance ports are gone. Private services can still serve other guests in the workspace. Ambiguous ownership keeps the reservation. Forced shutdown is unavailable. Leave lock and lease files in place.
