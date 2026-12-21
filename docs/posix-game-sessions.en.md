# Starting games on macOS and Linux

[简体中文](posix-game-sessions.md) | **English**

Install the game in an instance first. Choose **More → Start game…** on the instance card. Pick an app, enter its package name, or specify an activity. An offline instance shows its last saved list. Each launch checks the installation again.

```sh
modavd play 3 com.example.game
modavd play 3 com.example.game/.Main --wait --json
```

Replace 3 and the example package with your own instance index and package. A package alone uses its launcher entry. If the app is already in front, observation starts immediately. The `--timeout` flag sets the boot timeout. With `--wait`, the command returns when observation ends. Pressing Ctrl+C during observation leaves the game and emulator running.

| Host and engine | Window behavior |
| --- | --- |
| Apple Silicon macOS, Classic | AppKit tries to activate an existing window. A compatible core can delay the first show of a new window. Older cores show it as usual. |
| Linux x86_64, Next | Uses the existing launch and attach flow for the separate Fishtank window. Requires a graphical session and the window component. |

The menu entry is available only on supported graphical hosts. The existing boot flow handles window mode conflicts. A failed game launch leaves the instance and its data in place.

## From request to window

1. The [CLI](../internal/cli/commands.go) and [game picker](../internal/ui/web/js/play.js) both call `Manager.Start`. They validate the package and activity up front. Game launches are serialized per instance. The existing `start`, `start --launch`, and `launch` interfaces are unchanged.
2. The [boot flow](../internal/emu/start.go) starts or adopts the process and manages the execution bridge, guest setup, and private ADB. The session records the final QEMU PID, creation time, and Android `boot_id`. It will only issue launch commands with a confirmed identity.
3. The [session adapter](../internal/emu/game_posix.go) opens the app through [appctl](../internal/emu/appctl/launch.go). Each launch command checks the boot ID in the same guest shell. Once the app is in front, the session allows up to five more seconds for a visible, on-screen, drawn application window belonging to that package. System splash windows are excluded.
4. The manager releases both the window and the launch lock. Only the CLI's `--wait` continues sampling, with a pause of about two seconds between probes. The app must be out of the foreground with its main process absent for twelve continuous seconds. A sign-in flow with the game still running, unreadable output, or a long gap in sampling resets the timer. Thirty seconds of unavailable samples ends observation as disconnected.

## Directory responsibilities

| Location | Responsibility | Boundary |
| --- | --- | --- |
| [internal/posix](../internal/posix) | File identity, bounded reads, file locks, free space, and a one-use presentation lock | No ADB, engine, or UI imports |
| [internal/emu/game](../internal/emu/game) | Session state, Android window evidence, and exit detection | Accepts a process check and shell from the caller. Never takes ownership of a process |
| [internal/macos](../internal/macos) | AppKit, libproc, HVF, Metal, Keychain, and macOS filesystem behavior | Game selection and exit detection stay outside this package |
| [internal/linux](../internal/linux) | Linux process identity, listening ports, and the boot clock | [emu/window](../internal/emu/window) manages Fishtank |
| [internal/host](../internal/host) | Selects an implementation at build time behind existing host interfaces | Delegates file operations to POSIX or Windows implementations |
| [internal/emu](../internal/emu) | Connects instances, engines, apps, and sessions. Passes the lock only to a new windowed Classic process | Does not depend on AppKit types |
| [internal/ui/packages.go](../internal/ui/packages.go) | Guest package list and last snapshot shared by the game and per-app proxy dialogs. Keeps the original storage key | The launcher validates the selection again |

The [companion core patch](https://github.com/ModAVD/ModAVD/pull/774) receives a one-use empty file path via `MODAVD_GAME_WINDOW_GATE`. The manager holds an exclusive lock. The core checks ownership and mode on the open descriptor. The core clears the environment variable before starting workers. Qt polls every 100 milliseconds. The 30-second limit starts with the first display request. The Android desktop can still appear first if the game takes longer to launch. Failure to create the lock, manager exit, and application launch failure all allow the normal show path.

## Results and extension points

- Check `data.app.ok` first. App failures use the errors and exit codes from `start --launch`. On success, `data.game.window` is `drawn`, `timeout`, or `unavailable`. Only `drawn` confirms that Android reported the target window as drawn. The game may still be loading assets.
- An absent `data.game.end` means no end event was observed. Possible values are `exited`, `stopped`, `rebooted`, `disconnected`, and `canceled`. When `data.game.interrupted` is true, the session ended during launch or the initial window check. `stopped` and `rebooted` then exit with code 7. During subsequent `--wait` observation both events end the watch with code 0. Disconnection exits with code 6 and cancellation with code 8. A sampling gap after sleep resets both the absence and the disconnection timers.
- A reused instance receives one activation request even when Android window evidence is unavailable. `data.game.activation_failed` indicates that the host declined. A minimized window may need to be restored from the Dock. The manager never requests Accessibility permission for this.
- A future Fishtank presentation delay belongs in the separate window process so QEMU stays headless. If other callers need the package list, guest queries and snapshot storage can move out of the HTTP handler while retaining the metadata key. Process identity, clocks, and desktop activation remain platform-specific.
- From an Apple Silicon desktop session, run `MODAVD_TEST_GAME_WINDOW=1 go test -count=1 -run TestActivateGameWindowFromWorker ./internal/macos` to exercise a worker activating a hidden window in a separate test process. The probe checks process identity and window visibility and separately reports activation acceptance and actual focus.
- On hardware, exercise a cold start, a running instance, a missing app, system sign-in, guest reboot, manager termination, and a normal boot. Unit tests cannot verify desktop focus policy, graphics acceleration, or actual game loading.
