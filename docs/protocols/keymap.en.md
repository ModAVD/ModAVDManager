# Keymap documents

[简体中文](keymap.md) | **English**

[Keymap implementation and window integration](../../internal/keymap/README.en.md) · [CLI reference](../en/cli.md)

Each instance stores its keymap in `modavd-keymap.json` in the instance directory. The default path is `avd/mas_<i>.avd/modavd-keymap.json`. Renaming the instance leaves the path intact, and cloning the instance copies the document. A missing file starts at revision 0 with no profiles and mapping disabled.

## CLI actions

Use `modavd --root <root> keymap` followed by one of these actions. Pass UTF-8 JSON on standard input, or plain UTF-8 text for a single LDPlayer macro. The output is a single UTF-8 JSON object by default. Add `--json` for the standard CLI result envelope.

| Action | Input | Output |
| --- | --- | --- |
| `version` | | Default `schemaVersion`, highest `maxSchemaVersion` and `maxBytes` |
| `preview-ldplayer-macro` | One LDPlayer macro body in UTF-8, up to 64 KiB | Read-only report with source lines, press and release phases, cumulative waits and reference issues |
| `validate [--exchange]` | Instance document, or exchange file with `--exchange` | Validated object |
| `get <i>` | | Instance document |
| `capabilities <i>` | | Protocol version `protocol`, capability `source`, actions the instance can `execute` and `edit`, and guest keys it can send (`guestKeys`) |
| `save <i> --expect-revision N [--upgrade-v2]` | Full draft with revision N | Saved document |
| `import <i> --expect-revision N [--upgrade-v2]` | Exchange file | Saved document with new profile and binding IDs |
| `replace <i> --expect-revision N --profile ID [--upgrade-v2]` | Exchange file containing one profile | Saved document with a backup of the old profile |
| `undo-replace <i> --expect-revision N` | | Saved document with the old profile restored |
| `restore-v1 <i> --expect-revision N [--disable-mapping]` | | Back up v2 and restore the pre-upgrade v1 document at a new revision |
| `export <i> [--profile ID]` | | All profiles and macros, or the selected profile with its dependencies |
| `export <i> --macro ID` or `--macros` | | A standalone file with one or all macros |
| `macro-backups <i>` | | Pre-rollback v2 backup revisions, newest first |
| `export <i> --macros --backup-revision R` | | Export the library from backup R. Use `--macro ID` for a single macro. |

Use the revision from the last read or successful write for `N`. Each successful write advances the revision by one. A concurrent change returns exit code 5 with reason `revision_conflict` in the JSON error details. Reload the document before applying the draft again. The instance file records the requested settings. The emulator window reports the revision actually applied.

Import creates independent copies and adds a suffix to colliding names. It leaves the current selection and enable setting intact. Replace preserves the target ID, creates new binding IDs, and disables mapping when the target was selected. Undo restores the original profile and its previous enable setting in a new revision. The next successful write consumes or replaces the one backup.

## Capabilities

Check `source` in the output of `keymap capabilities <i>`. A running window reports `live`. A stopped instance returns `offline`. Classic reads the capabilities of the component selected for the next launch, while Next reports no capabilities offline. An undetermined source returns `unknown`. Capability records allow extra top-level fields. Instance documents and exchange files reject unknown fields.

In protocol 1, `execute` and `edit` share one `guestKeys` list, currently `["ESCAPE"]` or `[]`. To execute or edit a guest key, the corresponding array must contain `guestKey.v1` and `guestKeys` must contain the target key. Both matches are case-sensitive. Basic actions remain available if the protocol or key list is missing.

## Version 1 fields

An instance document has `schemaVersion`, `revision`, `activeProfileId`, `enabled`, and `profiles`. Field names are case-sensitive. An empty `activeProfileId` means no selection. `showHints` and `hintOpacity` are optional on input and default to false and 0.75. Replacement adds an optional `replacementBackup` with `profile`, `replacedRevision`, and `enabled`. Undo keeps the current enable setting if an older backup omits `enabled`. The CLI manages this backup and never uses a backup submitted in a draft.

An exchange file has `format: "modavd-keymap"`, `schemaVersion: 1`, and a nonempty `profiles` array. [Example exchange file](../../internal/keymap/testdata/example.modavd-keymap.json). It carries the mapping definitions only. Native import expects this format.

Each profile has an `id`, a `name`, a `viewport`, and `bindings`. `application.packageName` is optional metadata for classification. The viewport has `displayId: 0`, `width` and `height` in content pixels, and `rotation` in clockwise degrees (0, 90, 180, or 270). Each binding has its own `id`, `trigger`, and `action`.

The manager defaults a new profile's reference viewport to the instance's canvas size and startup orientation. If the emulator reports a reference mismatch for a portrait profile created by an older manager, select **Adapt to current view** in the emulator's editor. Check the control positions before saving. The reference viewport must match the current display rotation.

| Trigger `type` | Fields |
| --- | --- |
| `button` | `device` is `keyboard` or `mouse`, `code` is the key or button, and optional `modifiers` contains distinct `Control`, `Shift`, and `Alt` |
| `modifier` | `key` is `Control`, `Shift`, or `Alt`. `mode` is `isolatedTap` or `immediateHold` |
| `directional` | `up`, `down`, `left`, and `right` each name a distinct ordinary keyboard key |

Keyboard codes are `KeyA` to `KeyZ`, `Digit0` to `Digit9`, `Enter`, `Space`, `Tab`, `Escape`, `Backspace`, and `ArrowUp`, `ArrowDown`, `ArrowLeft`, and `ArrowRight`. Mouse codes are `MouseRight`, `MouseBack`, and `MouseForward`.

A paired Windows Next window also supports these physical keys.

- Function keys `F1` through `F24`. F11 alone toggles full screen. Bind it with a modifier. Alt+F4 and Ctrl+Alt+Delete remain system shortcuts.
- Editing and navigation keys `Insert`, `Delete`, `Home`, `End`, `PageUp` and `PageDown`.
- Keypad keys `Numpad0` through `Numpad9`, `NumpadAdd`, `NumpadSubtract`, `NumpadMultiply`, `NumpadDivide`, `NumpadDecimal` and `NumpadEnter`. The keypad is independent of the main keyboard and dedicated arrows.
- Punctuation keys `Minus`, `Equal`, `BracketLeft`, `BracketRight`, `Backslash`, `IntlBackslash`, `Semicolon`, `Quote`, `Backquote`, `Comma`, `Period` and `Slash`. Labels follow US key positions regardless of the input method.
- Middle mouse button `MouseMiddle`, triggered by pressing the wheel.

To load a selected profile with these keys, the window must report both `keymap.v1` and `extendedKeys.v1` in `execute`. Adding, changing or enabling such a profile also requires both in `edit`. Profiles can still be disabled or exported without a paired window.

Wheel up and down use mouse button codes `MouseWheelUp` and `MouseWheelDown`. Each notch produces a pulse. Taps queue up. A running swipe ignores another pulse, and macros follow their reentry settings. It cannot trigger a hold, directional skill, hold loop or two-phase macro. Unbound directions keep their usual behavior. Wheel bindings and `aim` require `wheelAim.v1` and `keymap.v1` for editing and execution. A skill keeps its last direction when the cursor leaves the picture.

| Action `type` | Fields |
| --- | --- |
| `tap` | `point` and `durationMs` |
| `hold` | `point` |
| `swipe` | Distinct `from` and `to` points, and `durationMs` |
| `swipeToCursor` | Fixed start `from` and `durationMs`. Omit `to`. Requires a `button` trigger. |
| `aim` | Hold a `button` to aim from `center` with the mouse and release to cast. The `radius` is a fraction of the shorter edge. |
| `sequence` | Tap sequence. Runs `steps` in order with a `button` trigger |
| `joystick` | `center` and `radius`. Use with a `directional` trigger |
| `ldPlayerJoystick` | `center` and `radius`. Use with a `directional` trigger. Preserves the touch movement and key release behavior of the default LDPlayer directional wheel. |
| `systemKey` | `key` is `BACK` or `HOME` |
| `guestKey` | The stored and reported key remains `ESCAPE`: Classic sends Android Escape (111); Next sends Android Back. Mode `pulse` sends one press and release. Mode `hold` follows the trigger and releases on cancellation. Overlapping holds keep the guest key pressed until the last trigger is released. A pulse during a hold releases the guest key immediately. Releasing the original triggers later sends no second release. Use an unmodified keyboard letter, top-row digit or Space. |

Points are two-element arrays `[x, y]` with values from 0 to 1 across the content area. The joystick radius is a fraction of the shorter content edge, greater than 0 and at most 0.5. The full circle must fit in the reference viewport. Durations are whole milliseconds from 1 through 10000. An isolated modifier tap supports `tap`, `swipe` and `systemKey`. An immediate modifier hold requires `hold` or a v2 hold-loop macro and conflicts with any combination using that modifier. Windows-reserved combinations are invalid.

**Swipe to cursor** samples the cursor position in the Android display once when the main key or mouse button goes down. The touch moves from `from` to that point and lifts automatically, even if the mouse moves. A cursor outside the display, over a black bar or at the start point produces no touch. Modifiers can accompany the trigger but cannot trigger the action alone. An example action is `{"type":"swipeToCursor","from":[0.25,0.5],"durationMs":250}`.

This action works in v1 and v2 profiles. Macro steps do not support it. Adding, changing or enabling a profile that uses it requires a paired Windows Next window reporting `protocol=1`, `source=live` and `runtime`, with both `keymap.v1` and `swipeToCursor.v1` in both `execute` and `edit`. Exporting and disabling the profile remain available offline.

You can create a tap sequence in the Windows emulator’s keymap editor or import a profile that contains one. A tap sequence has 1 to 64 steps, at least one `tap`, and a total duration of up to 60000 milliseconds. A `tap` step has `type`, `point`, and `durationMs`. A `wait` step has `type` and `durationMs`. Pressing the trigger button starts the sequence once. The sequence continues after release. Auto-repeat and another press of the same button during the sequence have no effect. Losing focus, pausing, using the emergency stop, reloading, opening the editor, or changing the viewport cancels the sequence. If a tap cannot start because all touch points are in use, the window shows “No free touch point” and skips the rest of that run. Earlier taps have already been released. To enable a profile containing tap sequences, use a Windows build of ModAVD with `sequence` support. Older managers reject instance documents and exchange files that contain `sequence`.

The file limit is 8 MiB, with up to 128 profiles and 256 bindings per profile. IDs use 1 to 64 ASCII letters, digits, underscores, or hyphens. Profile names have up to 128 Unicode characters. Viewport width and height are positive integers up to 16384.

## Native macros in version 2

- The [two-finger example](../../internal/keymap/testdata/two-fingers.modavd-macro.json) uses `format=modavd-macro`, `schemaVersion=2` and a nonempty `macros` array. The fingers go down at 0 and 40 ms and lift at 120 and 160 ms. Check it with `validate --exchange`.
- Both v2 instance documents and `modavd-keymap` exchange files require a `macros` array with up to 128 entries. Each macro binding uses a `button` or `modifier` trigger and an action such as `{"type":"macroRef","macroId":"two-fingers"}`. References must resolve within the file and both `viewport` values must match exactly. Standalone macros arrive unbound.
- Macros require `id`, `name`, `viewport`, `mode`, `reentry` and `onPress`. Each phase needs a touch or system key. A macro can contain up to 256 steps and 60 seconds of timed actions per run. Losing focus, pausing, disconnecting, stopping or changing profiles cancels the run and releases contacts.
- By default, `reentry=ignore` ignores presses during a run. Single-run macros also support `restart`. A fresh press releases the current contacts and starts at the first step without queuing. Keyboard auto-repeat cannot restart or toggle a run.
- With `mode=holdLoop`, releasing the main button or any required modifier stops the loop. With `mode=toggleLoop`, press again to stop. Both modes omit `onRelease` and require `loopIntervalMs` (20–10000 ms after each completed run). Optionally set either `loopCount` (1–10000 runs including the first) or `loopDurationMs` (1–86400000 ms including intervals, releasing contacts at the deadline). Omit both to control the loop manually.
- For Ctrl, Shift or Alt alone, use `immediateHold` for hold loops. This conflicts with chords using that modifier. Use `isolatedTap` for single runs and toggle loops. Two-phase macros require a regular key or mouse button.
- `{"op":"systemKey","key":"BACK"}` and `{"op":"systemKey","key":"HOME"}` send short Android Back and Home presses. Enter `systemKey BACK` or `systemKey HOME` in the command editor. Release all of the macro’s fingers first. Navigation cancels other mapped inputs and lets this macro continue.
- With `mode=once`, the press phase runs to completion even after key release. A [press and release macro](../../internal/keymap/testdata/press-release.modavd-macro.json) uses `mode=pressRelease` with an additional `onRelease` array. Choose **Add release phase** to edit and preview each phase independently. A normal key release discards pending press steps, lifts the contacts owned by this run and starts the release phase with empty slots. Cancellation only lifts contacts and skips the release phase.
- `tap` and `hold` take a `slot`, `point` and `durationMs`. A `swipe` uses distinct `from` and `to` positions in place of a point. Coordinates range from 0 to 1. A `wait` takes only a duration. Each timed step takes 1 to 10000 ms, with a combined limit of 60000 ms excluding time spent waiting for the physical key release.
- `touchDown` and `touchMove` take a `slot` and `point`. A `touchUp` takes only a `slot`. The parameterless `releaseMacroTouches` lifts only contacts owned by the current run. Slots 0 to 7 can overlap. Hold each contact for at least 1 ms before moving or lifting it. Only the press phase of a press and release macro can leave contacts down. Every other phase must lift all contacts before it ends.

In the macro editor, use **Export full draft** when offline or after a save conflict to keep all profiles, macros and bindings. **Export selected macro** includes a single macro. **Copy from another instance** reads one profile at a specific source revision. Import assigns new profile, binding and macro IDs and preserves shared references within the copy. Undoing a replacement also removes any macros added by that replacement. A single profile without macro references still exports as v1.

Confirm the upgrade before the first v2 write. For the CLI, add `--upgrade-v2` to `save`, native `import` or `replace`. Adding, editing or enabling macros requires a paired Next window that reports both `keymap.v2` and `macro.once.v2` in both `execute` and `edit`. Press and release macros also require `macro.pressRelease.v2` in both arrays. Older components cannot read v2. Using v1 alone leaves the format unchanged. Loops, restart on re-press, system keys inside macros and standalone modifier bindings additionally require `macro.controls.v2` in both lists.

The upgrade saves `modavd-keymap.json.v1-rN.json` beside the document, where N is its previous revision. **Restore v1…** or `restore-v1` saves the current `modavd-keymap.json.v2-rN.json` before restoring the entire pre-upgrade snapshot. A failed backup leaves the current document intact. These backups are instance snapshots. Use export to share profiles.

After a rollback, go to **Key mapping → Macros → Macro editor → Recover from backup** and choose the backup and macros you want. The manager adds independent copies to the draft and keeps your current profiles and bindings. You can preview or export them offline. Saving to a v1 instance still requires a compatible window and confirmation to back up and upgrade. On the command line, list revisions with `macro-backups`, retrieve the macros with `export`, and pass the result to `import` if needed. Profiles export in v1 format when the library is empty.

If the window cannot confirm support for a guest Esc or **Swipe to cursor** binding in the backup, cancel and retry with the matching window open or choose **Turn off and restore** (`--disable-mapping` on the command line). This preserves profiles and bindings, clears the active selection and keeps mapping off even after undoing a replacement. Enabling the binding again still requires a compatible window.

## Operation recordings

In the manager, open **Key mapping** and choose **Recordings** to edit offline. Adjust delays and coordinates, trim complete gestures, or append a recording with the same viewport. Removing a press or release removes the entire gesture on that finger. Save the library to apply edits and imports. Copying to another instance writes there immediately and preserves existing recordings. Export a single recording or the library as `.modavd-record.json`. Exporting as a one-shot macro uses original timing without speed or repeat settings. Conversion rejects unsupported events and macros exceeding 256 steps or 60 seconds.

Update both the Windows Next window and the manager. The manager advertises `recordings.v1` at launch. Before converting a recording to a macro, separate events whose order within a millisecond conflicts with the macro order of moves, lifts and presses. From the title bar menu, open **Operation recordings** and choose **Record**. Interact with the Android display. Use the title bar to pause or resume. Click the check mark to finish, then name and save the recording. **Stop** ends recording or playback and suspends key mappings until you resume them in **Key mapping**. Select a recording to play, edit or delete it. Switching recordings or closing the dialog prompts you to discard pending edits. You can try playback settings without saving them. Save before closing the window. An unsaved recording lives only in that window.

- Capture includes display 0 touches, left clicks translated to touch, mapped touches, Back and Home. The recorder stores the actions sent to Android and omits physical key codes and typed text. Pausing ends active touches in the recording. Input during the pause still reaches Android. Detected text input, focus loss, rotation or opening the mapping editor interrupts recording and playback.
- Playback checks orientation and aspect ratio. Start from the same screen as before. Playback does not inspect the app. Switching tabs, manual navigation or new input can interrupt playback. Pausing lifts held fingers and resuming presses them again at their last positions.
- Each instance stores up to 128 recordings in `modavd-recordings/library.json` with an 8 MiB limit for the library. `keymap recordings <i>` reads the library. `keymap save-recordings <i> --expect-revision N` replaces it from standard input. Keep the `revision` you read and reload before retrying a conflicting edit. Saving does not start playback or change key mappings.
- The library contains `format="modavd-record"`, `schemaVersion=1`, `revision` and `recordings`. Each recording has an `id`, `name`, `viewport`, `playback` and `events`. Each timeline holds up to 60,000 events over one hour. `atMs` is the nondecreasing offset in milliseconds. Each `touchDown`, `touchMove` and `touchUp` has a local `slot` from 0 to 7 and a normalized `point`. Every press must have a release. Navigation uses `op=systemKey` with `key` set to `BACK` or `HOME`.
- Set `playback.speed` from 0.5 to 4 and `loopIntervalMs` from 20 to 60000. Use `loopMode=count` with `loopCount` from 1 to 10000, `duration` with `loopDurationMs` from 1 to 86400000, or `manual` without either limit.

## Vendor import

In the manager, choose **Key mapping → Import from another emulator**. It lists the LDPlayer and MuMu instances on this computer; you can also choose a profile file. The profile is read at once, with the number of keys that can be imported and the ones that will be skipped. For LDPlayer the dimensions come from the file and the rotation is fixed at 0°. MuMu supports preview only: open **Conversion details** and enter the original display dimensions and rotation. **Conversion details** shows the result for each control. Import uses the same file and options. New copies start inactive, and partial profiles keep their omitted row numbers and reason codes in `vendorOrigin`. The package name is classification metadata. Imports use action positions and the ModAVD hint style. A controlled LDPlayer export showed hint offsets affect the on-screen label while leaving the guest touch point unchanged within a pixel.

On Windows, select a source instance, then one of its profiles. LDPlayer lists shared custom KMP files in the installation's data folder for apps recorded by the source instance. MuMu lists JSON profiles shared by the installation, regardless of the apps installed in the source instance. ModAVD reads files on the host. If discovery cannot find your installation, instance, or profile, use **Choose profile file…** to choose the original file.

| File format | Accepted controls |
| --- | --- |
| LDPlayer JSON KMP | Custom schema 0 profiles with an exact package and a fixed landscape display at rotation 0. Explicit dimensions must match the file. Under the standard keyboard settings, ordinary A–Z, top-row digits, and Space with three stationary curve points convert to touch holds. A stationary two-point curve must have a first timing field of 0 and a second of 2 through 11 ms. |
| MuMu JSON with `info`, `keymaps`, and `param` | Preview identifies rows. Control behavior awaits source verification. |

LDPlayer `ClassKeyboardPoint` converts to a fixed-point `hold` when the type is 0, all four press and release duration fields are zero, and the control has no second key. The reference viewport is fixed in landscape orientation. Conversion uses the position in `point`. Fixed-point controls also support trailing package wildcards such as `org.example.*`. Wildcard imports omit `application.packageName`. In a 2560×1440 LDPlayer probe, D, Space, and the top-row 1 key held a contact at the source coordinates until key release.

Fixed-point holds and the guest Escape pulse references described below accept `mouseScrollType` of 0 or 2, an empty `cursor` or `lolCursor`, and `hireslatency` of 0 or omitted. Message text, duration and visibility can each be set or omitted. Ordinary curves and directional controls still require standard settings.

For letters and digits, turn on **Use the US keyboard layout** if the source and target layouts use those key positions. The CLI option is `--keyboard-layout us-qwerty`. Space can be converted without this confirmation.

The CLI preview reports `sourceVersion` as `unknown` because the file format alone does not identify the installed emulator version. The preview resolves a fixed-point alias when its press phase contains only `key-down K` and its release phase contains only `key-up K`. Both must refer to the same unique, convertible fixed-point control in the source file. In 24 overlapping-key trials LDPlayer shared one contact and lifted it on the first release. Native holds own separate contacts. The candidate therefore keeps the original fixed point and the preview reports `incompatible_shared_touch` on each alias. The preview reports immediate press/release pairs, additional actions, ambiguous references, and calls to other macros. Conversion does not run a source emulator or a macro.

For an isolated two-coordinate `touch x y`, the preview scales each axis from the declared `size` to the KMP reference canvas and rounds down to a pixel. An Android display override can crop that canvas. In the sample without `size`, the guest received only a key event.

For an isolated three-argument `touch x y t` whose basis matches the reference display, the preview also shows the predicted source point. LDPlayer 14.0.39.0 produced brief contacts with t set to 10, 40, or 120. Copying 40 or 120 into a native tap’s `durationMs` held the contact longer. With t omitted, a native configuration that preserves rapid re-presses has yet to be verified. The importer reports `unmapped_touch_time` for the timed form and `unmapped_tap_retrigger` for the untimed form. Independent supported controls remain importable.

A press phase containing only adjacent `key-down K` and `key-up K` instructions can produce a guest-key pulse in Classic (Android Escape, keycode 111) if K uniquely identifies a verified stationary `SendRawKey 27` curve. Next sends Android Back, so the preview reports `incompatible_key_output` and requires separate confirmation to save a modified copy. The target must advertise `guestKey.v1` in both `execute` and `edit` and list `ESCAPE` in `guestKeys`. Otherwise the preview reports `runtime_capability_required`. In the 19-row file from #402, the portable preview imports D, Space and 1. A compatible Classic instance also imports F. The direct Escape binding on 0 stays pressed when LDPlayer loses focus. Native holds release on cancellation, so the preview always reports `incompatible_key_cancel` for that row.

The LDPlayer preview can label fixed points, tap sequences, key references, key release actions, multi-touch, and mouse input. When a key reference uniquely matches a trigger in the source profile, the preview shows the target row number. The preview omits the source macro text.

Expand **Macro steps and cumulative waits** to see source lines, coordinates, time arguments, reference targets and the sum of preceding `wait` instructions. The press and release phases each start at zero. For example, `touch`, `wait 47`, `touch`, `wait 83`, `touch` gives offsets of 0, 47 and 130 ms for the three touches. LDPlayer settings, repeated presses and occupied contacts can affect actual event times. In an isolated LDPlayer 14.0.39.0 instance, the two touches separated by the same `wait 163` started 161–165 ms apart with `hireslatency` set to 0 and 226–242 ms apart with that field omitted.

Compatible imports skip the two-tap macros with waits of 12, 30, or 163 milliseconds in the tested profile. In rapid bursts of 3 to 6 presses, LDPlayer kept every trigger and produced 6 to 12 taps. ModAVD's `sequence` ignores another press of the same binding during playback and stops on focus loss.

In **Conversion details**, select each change you accept and save a separate profile. The file includes the compatible bindings and the selected changes. Changing the selection resets confirmation of any remaining omissions. Saving leaves the instance untouched. With a paired window that supports single-run macros, you can also save only the selected tap sequences as macros. The omission count then includes compatible keys. The macros have no bindings and ignore repeat presses while running. Import the file separately in a version that supports its actions. Older versions may reject tap sequences or guest keys.

The manager offers these changes only when the source explicitly sets `hireslatency=0`, the target window can execute and edit `keymap.v1`, and the controls pass layout, conflict and option checks.

- Two distinct fixed points separated by one of the waits above can become a tap sequence when `size` matches the reference display. Each tap lasts 2 ms, with 2 ms deducted from the intervening wait. Coordinates are normalized to the last pixel on each axis, as in the window editor.
- A stationary curve bound directly to Escape also requires guest-key support. A hold maps to Escape in Classic and Back in Next. Losing focus or pulsing the same guest key through another binding releases it.
- In Next, an Escape pulse referencing that curve also requires guest-key support. Confirm the change to an Android Back pulse to include it in the separate file.

For the layout in #402, when the above requirements are met, Classic offers R, T, Y and 0 in addition to four compatible bindings. Next has three compatible bindings and requires separate confirmation for F as well. Selecting all changes produces a file with eight bindings and eleven omissions.

The default directional wheel saved by the LDPlayer 14.0.39.0 editor converts to `ldPlayerJoystick`. The source control must be `ClassKeyboardDisc` type 0 with default keyboard settings and four distinct ordinary keys. Conversion calculates the radius in pixels using the source width, then normalizes it to the shorter edge. The full circle must fit within the display. The preview reports out-of-bounds controls, other modes, and unknown settings. Convertible controls with shared keys are omitted as conflicts. The check includes the second key of a chord.

Enabling a profile with `ldPlayerJoystick` requires a ModAVD emulator that supports LDPlayer directional wheels. An older emulator can keep using the current profile with ordinary actions while the imported copy remains unselected. Selecting a profile with the new action pauses mapping. The emulator reports that it cannot read or apply the profile.

Older Managers reject files containing the new action, even when the profile is unselected. They can still read partial imports that contain only existing actions, such as a profile that keeps ordinary buttons after an out-of-bounds wheel is omitted.

Adding, editing or enabling a profile with `guestKey` requires both execution and editing support for the target key. If either is missing, the manager rejects the write and preserves the original file and revision. A windowed launch checks only execution support for the enabled profile.

After downgrading the emulator, select a compatible profile or choose **Disabled** in the manager. Disabling mapping clears the incompatible selection and keeps the profile available for export. If an older document already has mapping disabled with an unsupported profile selected, the manager omits the keymap document from that launch and leaves the file unchanged.

To downgrade the manager itself, first prepare each affected instance. The older CLI validates every profile in the document, including inactive profiles and the replacement backup.

1. With the newer CLI, save the full output of `keymap get <i>` as a separate UTF-8 JSON file, including any `replacementBackup`. Use `keymap export <i> [--profile ID]` to keep separate exchange copies of profiles as needed.
2. In a copy of the full document, remove bindings the older version does not support (such as `guestKey` or `swipeToCursor`) or their profiles and remove `replacementBackup`. Select a compatible profile, or set `activeProfileId` to an empty string and `enabled` to `false`. Pass the copy on standard input to the older CLI’s `keymap validate`.
3. Pass the validated copy to the newer CLI’s `keymap save <i> --expect-revision N`, using the draft’s `revision` for N. Read the saved result with the newer `keymap get <i>` and verify it with the older `keymap validate` before switching Managers.

In the CLI, pass the source file on standard input. Without an instance number, `preview-import` uses the portable set of actions. With an instance, it checks the running window or, for a stopped instance, the component selected for the next launch. Inspect the result with `keymap capabilities <i>`. Import the same source with the same options and use the instance preview’s `candidateHash` for `CANDIDATE`. If a component change alters the candidate, preview again. On Next, preview again even if you only changed an omitted row or reopened the window. The Manager wizard passes this hash automatically. A CLI vendor import without `--candidate-hash` uses the portable actions only.

Both examples assume revision 0 on the target instance. Check it with `keymap get 1` and use the current revision for `--expect-revision`.

```text
modavd keymap preview-import 1 --vendor ldplayer --rotation 0 --keyboard-layout us-qwerty
modavd keymap import 1 --expect-revision 0 --vendor ldplayer --candidate-hash CANDIDATE --rotation 0 --keyboard-layout us-qwerty --allow-partial
```

For a local emulator, list the installations, instances, and profiles in order. This example imports an LDPlayer profile from source instance 2 to ModAVD instance 1.

```text
modavd keymap sources --vendor ldplayer
modavd keymap sources --vendor ldplayer --source-install INSTALL
modavd keymap sources --vendor ldplayer --source-install INSTALL --source-index 2
modavd keymap preview-import 1 --vendor ldplayer --source-install INSTALL --source-index 2 --source-file FILE --rotation 0 --keyboard-layout us-qwerty
modavd keymap import 1 --expect-revision 0 --vendor ldplayer --candidate-hash CANDIDATE --source-install INSTALL --source-index 2 --source-file FILE --source-hash HASH --rotation 0 --keyboard-layout us-qwerty --allow-partial
```

Use the listed `id` values for `INSTALL` and `FILE`. Use the preview's `sourceHash` for `HASH`. If the source file changes, preview it again before importing.
