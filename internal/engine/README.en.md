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

`create` initializes the guest headlessly, syncs and stops it. `start` defaults to headless. The `--window` flag requires a [configured display](#standalone-display-on-macos). Every boot pins directory identities, program and ports before moving through `intent`, `launching`, `bound` and `ready`. Both private ADB servers must identify the same guest. Android and the package manager must be ready. Repeat `start` after a timeout to adopt that boot. Native workspaces skip the detached watcher because it receives only a root path. After a guest-only reboot, run `start` again.

`stop` verifies ownership, runs `sync` on the script server, rechecks the boot ID and records `draining` before sending `emu kill`. It releases the lease only after the launcher, QEMU, registration, lock and all three instance ports are gone. Private services can still serve other guests in the workspace. Ambiguous ownership keeps the reservation. Forced shutdown is unavailable. Leave lock and lease files in place.

## Standalone display on macOS

Manager does not yet bundle `NextDisplay.app`. Native Apple silicon builds with cgo can use a separately configured copy from Core. Set `MODAVD_NEXT_DISPLAY` to the bundle name or a subpath relative to the CLI executable. The engine remains headless if the binding is absent, the bundle is missing or verification fails. Release mode requires Developer ID Application signatures from the same team and the respective identifiers `org.modavd.cli` and `org.modavd.NextDisplay.lab`.

The engine definition always starts a headless process with `WindowNone`. Manager checks the standalone display binding per operation. A help request shares one result across its entries. `start --window` verifies the binding before boot and again before launching a new display. `window show` checks the signed bundle once, just before launch or before contacting an existing display. Both `list` and `status` check the live process, lease and mutual signature challenge without scanning the whole bundle.

The selected workspace root may be a symlink. Manager resolves the root, creates private directories before launch and rejects links below the root. All five components of `Library/Caches/TemporaryItems/avd/running` must belong to the current user. Read-only queries leave permissions alone. At startup Manager tightens legacy 0755 directories to 0700 through verified file descriptors. Links, directories writable by others and a shared private home still block startup.

For local development, ad-hoc sign both products in a trusted isolated workspace. Run this example from the program directory containing both products. It creates a private `mv.peer.<label>` in the system user temporary directory. Regenerate it after rebuilding. Pass only the short label. Keep digests, tokens and paths out of the label.

```sh
umask 077
export MODAVD_NEXT_DISPLAY=NextDisplay.app
label=$(python3 -B -I - <<'PYTHON'
from pathlib import Path
import os, re, secrets, subprocess
root = Path(subprocess.check_output(["getconf", "DARWIN_USER_TEMP_DIR"], text=True).strip()).resolve()
assert root.is_relative_to("/private/var/folders") and root.stat().st_uid == os.getuid()
def digest(name):
    data = subprocess.check_output(["codesign", "-d", "--verbose=4", name], stderr=subprocess.STDOUT)
    return re.search(rb"(?m)^CDHash=([0-9a-f]{40})$", data)[1]
pair = digest("./modavd") + b"\n" + digest("NextDisplay.app") + b"\n"
label = secrets.token_hex(8)
with (root / ("mv.peer." + label)).open("xb") as f:
    f.write(pair)
print(label)
PYTHON
) && export MODAVD_NEXT_PEER_MANIFEST="$label"
./modavd --json help start
./modavd --json start 0 --window
./modavd --json status 0
```

Pass the same bindings when `cmd/modavd-macos` invokes the CLI. In `--json help start`, find the `data.commands[]` entry whose `name` is `start`. Enable window actions only if `options[].flag` includes `--window`.

| Command | Behavior and result |
| --- | --- |
| `start <i> --window` | Boot headlessly or adopt the running guest. Verify the process, lease, boot ID and first heartbeat before opening a new instance via NSWorkspace. Query and activate an existing grant. Return the result using the authenticated receipt. On success `data.instance.window=true` and `window_pid` identifies the display. |
| `start <i> --headless` | Preserve the headless boot flow and leave an existing display alone. |
| `status <i>`, `list` | Read `data.window` or `data.instances[].window`. A verified grant with a fresh heartbeat stays active while hidden or reconnecting video. New input waits for the first frame of the new stream. |
| `window <i> show\|hide\|detach` | Reveal or attach, hide temporarily, or close the display. Closing or detaching leaves the guest running. |
| `start <i> --window --launch <package>`, `play <i> <package> [--wait]` | Open the app only after `Active`. The separate `data.game.window` returned by `play` describes the guest app and can be `drawn`, `timeout` or `unavailable`. |
| `stop <i>` | Send `Revoke` to the matching session. Log a warning if unconfirmed and continue with guest verification and sync. After shutdown, only remove a matching record if its display has exited. The `--force` flag stays disabled. |

The display replies to the initial handoff with `Preparing` immediately. Manager polls `Status` until `Ready` and persists the grant before committing. Revocation remains available while waiting for the first frame. An expired deadline returns `timeout`. Explicit cancellation returns `canceled`. A failure before handoff abandons only the new launch and its unsent record, so a retry can proceed immediately. A lost receipt triggers a query to the same session without resending credentials. After a forced exit, a new attachment or stop can reclaim verified, unused sockets and input locks for that boot.

With `window_protocol=1`, each private Unix socket connection authenticates both peers by audit token and code signature. Credentials and one read-only heartbeat FD are transferred once. An independent `/bin/cat -u` forwards only the fixed boot ID output stream after the controller exits. Input is bound to one process and boot. EOF or three seconds of awake time without a valid heartbeat closes the display. Use `window <i> show` to reconnect if the stream disconnected during sleep. Retain the manifest for further calls. After all sessions close, remove the manifest you created and unset both variables.
