# Keymap documents

Each instance has one `avd/mas_<i>.avd/modavd-keymap.json`. Renaming the instance leaves the path intact, and cloning the instance copies the document. A missing file starts at revision 0 with no profiles and mapping disabled.

Use `modavd --root <root> keymap` followed by one of these actions. Pass UTF-8 JSON on standard input, or plain UTF-8 text for a single LDPlayer macro. The output is a single UTF-8 JSON object by default. Add `--json` for the standard CLI result envelope.

| Action | Input | Output |
| --- | --- | --- |
| `version` | | Default `schemaVersion`, highest `maxSchemaVersion` and `maxBytes` |
| `preview-ldplayer-macro` | One LDPlayer macro body in UTF-8, up to 64 KiB | Read-only report with source lines, press and release phases, cumulative waits and reference issues |
| `validate [--exchange]` | Instance document, or exchange file with `--exchange` | Validated object |
| `get <i>` | | Instance document |
| `capabilities <i>` | | Protocol version `protocol`, capability `source`, actions the instance can `execute` and `edit`, and guest keys it can send (`guestKeys`) |
| `save <i> --expect-revision N` | Full draft with revision N | Saved document |
| `import <i> --expect-revision N` | Exchange file | Saved document with new profile and binding IDs |
| `replace <i> --expect-revision N --profile ID` | Exchange file containing one profile | Saved document with a backup of the old profile |
| `undo-replace <i> --expect-revision N` | | Saved document with the old profile restored |
| `restore-v1 <i> --expect-revision N [--disable-mapping]` | | Back up v2 and restore the pre-upgrade v1 document at a new revision |
| `export <i> [--profile ID]` | | All profiles and macros, or the selected profile with its dependencies |
| `export <i> --macro ID` or `--macros` | | A standalone file with one or all macros |
| `macro-backups <i>` | | Pre-rollback v2 backup revisions, newest first |
| `export <i> --macros --backup-revision R` | | Export the library from backup R. Use `--macro ID` for a single macro. |

Use the revision from the last read or successful write for `N`. Each successful write advances the revision by one. A concurrent change returns exit code 5 with reason `revision_conflict` in the JSON error details. Reload the document before applying the draft again. The instance file records the requested settings. The emulator window reports the revision actually applied.

Import creates independent copies and adds a suffix to colliding names. It leaves the current selection and enable setting intact. Replace preserves the target ID, creates new binding IDs, and disables mapping when the target was selected. Undo restores the original profile and its previous enable setting in a new revision. The next successful write consumes or replaces the one backup.

When launching a windowed instance, the manager and CLI pass its root, instance index, and absolute document path in `MODAVD_KEYMAP_MANAGED_CONTEXT`. The editor saves to the instance when all three match the current launch settings. When a standalone snapshot is selected, the settings differ, or an older manager omits the ownership context, the new emulator can still read the profile and **Save a copy** of edits. Restart the instance with the matching manager to save directly to it.

On Windows, open **More → Key mapping** in the instance settings to manage profiles even when the instance is off. Each change is saved at once and can be undone from the status line. If the window editor or the CLI has changed the document meanwhile, the manager reads it again and applies the change to the new revision; when the profile in question differs, nothing is written and you are asked to try again. A native file that needs the upgrade, has another reference display, or holds macros, several profiles or guest keys is listed before it is imported. Import adds copies and the enabled profile stays the same. Click **⋯** beside a profile and choose **View positions** to check each contact, joystick range or swipe direction on the reference display. System navigation keys show only their action. Use the editor in the emulator window to check positions and see which profile is in effect.

With mapping enabled in a paired window, press the square stop button beside the keyboard icon to stop all mapped input. The stop lasts for this window session and survives reloads and guest reconnects. Choose **Resume mapping** in the window’s **Key mapping** editor, close the editor and press a key again to continue. The saved activation state stays unchanged.

With a matching new manager and Next window you can start with a guest-key profile selected. The manager passes a per-launch identifier in `MODAVD_KEYMAP_NEXT`. The window pauses mapping, reports its capabilities and requests a validated document through the bundled CLI's `window-load` callback. The callback checks the window, document and running engine process. If the initial handshake fails, the window retries the read once after 250 ms. Mapping stays paused during verification. Writes are never retried automatically. Pausing, reconnecting or opening a new window invalidates older callbacks. The manager compares the saved revision with the window state when the page opens, when it gets the focus again and after each save. Older windows only show the applied revision in the window itself.

**Import from another emulator** shows how many keys can be imported and which are not supported. **Conversion details** opens the full preview, which can be filtered by key or conversion result. Filtering leaves the import selection unchanged. Choose **Paste LDPlayer macro** to inspect a single macro and click a diagnostic to locate its source line. Load the entire LDPlayer profile to check for key conflicts, missing references or cycles. Pasted text never writes to an instance. Select a numbered reference to jump to the corresponding row. In Next, **Export report** lists results, row numbers, diagnostics and referenced rows for the entire profile. It omits bindings, coordinates, vendor macro text, file paths and import hashes.

In Classic, capabilities come from the running window’s report (`live`) or the `.mdkey` section of the QEMU executable for the next launch (`offline`). The source is `unknown` if the manager cannot determine it. The manager ignores additional top-level fields in both capability records. Instance documents and exchange files still reject unknown fields. For the new engine, the manager only accepts a report from this launch of the verified window program (`fishtank.exe`). It checks the window process record, the report’s PID, creation time, instance and document, and the protocol property on the current main window. An absent or mismatched report returns `unknown`; a stopped instance returns `offline` without claiming capabilities. The `.mdkey` section shared by the classic engine and older window programs does not prove new-engine support. With an older window that cannot pair, disable mapping if the selected profile uses `guestKey`. If it is already disabled but still selected, choose **Clear selection**. The profile stays available. Reopen the window. Once the window confirms support, you can import, edit and enable profiles with guest keys. This restriction does not apply to `systemKey` with `BACK`. Without confirmation the window still opens and leaves the original file intact. An unreadable or invalid document is not passed to the window; the Manager logs why and keeps the original file. In protocol 1, `execute` and `edit` share one `guestKeys` list, currently `["ESCAPE"]` or `[]`. To execute or edit a guest key, the corresponding array must contain `guestKey.v1` and `guestKeys` must contain the target key. Both matches are case-sensitive. Basic actions remain available if the protocol or key list is missing.

## Version 1 fields

An instance document has `schemaVersion`, `revision`, `activeProfileId`, `enabled`, and `profiles`. Field names are case-sensitive. An empty `activeProfileId` means no selection. `showHints` and `hintOpacity` are optional on input and default to false and 0.75. Replacement adds an optional `replacementBackup` with `profile`, `replacedRevision`, and `enabled`. Undo keeps the current enable setting if an older backup omits `enabled`. The CLI manages this backup and never uses a backup submitted in a draft.

An exchange file has `format: "modavd-keymap"`, `schemaVersion: 1`, and a nonempty `profiles` array. [Example exchange file](testdata/example.modavd-keymap.json). It carries the mapping definitions only. Native import expects this format.

Each profile has an `id`, a `name`, a `viewport`, and `bindings`. `application.packageName` is optional metadata for classification. The viewport has `displayId: 0`, `width` and `height` in content pixels, and `rotation` in clockwise degrees (0, 90, 180, or 270). Each binding has its own `id`, `trigger`, and `action`.

The manager defaults a new profile's reference viewport to the instance's canvas size and startup orientation. If the emulator reports a reference mismatch for a portrait profile created by an older manager, select **Adapt to current view** in the emulator's editor. Check the control positions before saving. The reference viewport must match the current display rotation.

| Trigger `type` | Fields |
| --- | --- |
| `button` | `device` is `keyboard` or `mouse`, `code` is the key or button, and optional `modifiers` contains distinct `Control`, `Shift`, and `Alt` |
| `modifier` | `key` is `Control`, `Shift`, or `Alt`. `mode` is `isolatedTap` or `immediateHold` |
| `directional` | `up`, `down`, `left`, and `right` each name a distinct ordinary keyboard key |

Keyboard codes are `KeyA` to `KeyZ`, `Digit0` to `Digit9`, `Enter`, `Space`, `Tab`, `Escape`, `Backspace`, and `ArrowUp`, `ArrowDown`, `ArrowLeft`, and `ArrowRight`. Mouse codes are `MouseRight`, `MouseBack`, and `MouseForward`.

| Action `type` | Fields |
| --- | --- |
| `tap` | `point` and `durationMs` |
| `hold` | `point` |
| `swipe` | Distinct `from` and `to` points, and `durationMs` |
| `sequence` | Tap sequence. Runs `steps` in order with a `button` trigger |
| `joystick` | `center` and `radius`. Use with a `directional` trigger |
| `ldPlayerJoystick` | `center` and `radius`. Use with a `directional` trigger. Preserves the touch movement and key release behavior of the default LDPlayer directional wheel. |
| `systemKey` | `key` is `BACK` or `HOME` |
| `guestKey` | The stored and reported key remains `ESCAPE`: Classic sends Android Escape (111); Next sends Android Back. Mode `pulse` sends one press and release. Mode `hold` follows the trigger and releases on cancellation. Overlapping holds keep the guest key pressed until the last trigger is released. A pulse during a hold releases the guest key immediately. Releasing the original triggers later sends no second release. Use an unmodified keyboard letter, top-row digit or Space. |

Points are two-element arrays `[x, y]` with values from 0 to 1 across the content area. The joystick radius is a fraction of the shorter content edge, greater than 0 and at most 0.5. The full circle must fit in the reference viewport. Durations are whole milliseconds from 1 through 10000. An isolated modifier tap supports one-shot actions. An immediate modifier hold requires `hold` and conflicts with any combination using that modifier. Windows-reserved combinations are invalid.

You can create a tap sequence in the Windows emulator’s keymap editor or import a profile that contains one. A tap sequence has 1 to 64 steps, at least one `tap`, and a total duration of up to 60000 milliseconds. A `tap` step has `type`, `point`, and `durationMs`. A `wait` step has `type` and `durationMs`. Pressing the trigger button starts the sequence once. The sequence continues after release. Auto-repeat and another press of the same button during the sequence have no effect. Losing focus, pausing, using the emergency stop, reloading, opening the editor, or changing the viewport cancels the sequence. If a tap cannot start because all touch points are in use, the window shows “No free touch point” and skips the rest of that run. Earlier taps have already been released. To enable a profile containing tap sequences, use a Windows build of ModAVD with `sequence` support. Older managers reject instance documents and exchange files that contain `sequence`.

The file limit is 8 MiB, with up to 128 profiles and 256 bindings per profile. IDs use 1 to 64 ASCII letters, digits, underscores, or hyphens. Profile names have up to 128 Unicode characters. Viewport width and height are positive integers up to 16384.

## Native macros in version 2

In Next, use **Key mapping → Macros** to create, copy, export and delete macros, remove steps, or import macros from a native file. Click the key on the right, then press and release a key to set the trigger in the current profile. Everything else is in the **Macro editor**. Focus a coordinate field and click the reference display to pick a point. Scrubbing the timeline and previewing only draw contacts. Bind the macro to a profile with a matching display or create a new profile with the same name. Choose **Capture key**, press and release the main key, then select **Bind** to confirm the shortcut. The modifiers are read at key-down. Losing focus cancels capture. Select the right or side mouse buttons from the list. Unbinding keeps the macro. In the editor, remove all references before deleting it; deleting it on the **Macros** page removes its bindings as well and can be undone. Editing a shared macro affects every profile that uses it.

In the macro editor, use **Extract tap sequences…** to create standalone macros from existing `sequence` bindings. **Import macros…** can also extract them from a v1 file. The original keys, positions and waits stay intact. Each new macro uses slot 0 and needs a separate binding. Each timeline row represents one slot. Click or drag to view the contacts at a specific time. An arrow marks a contact held until key release.

**Edit instructions…** and the step table share one set of actions. Enter one instruction per line, with coordinates from 0 to 1. The table shows percentages. For example, `tap 0 0.3 0.6 40` taps at (30%, 60%) for 40 ms using slot 0. Blank lines do not count as steps. **Apply to steps** validates the input before replacing the steps. You can undo and redo edits. The instance stores only the resulting steps.

In the macro editor, use **Export full draft** when offline or after a save conflict to keep all profiles, macros and bindings. **Export selected macro** includes a single macro. **Copy from another instance** reads one profile at a specific source revision. Import assigns new profile, binding and macro IDs and preserves shared references within the copy. Undoing a replacement also removes any macros added by that replacement. A single profile without macro references still exports as v1.

- The [two-finger example](testdata/two-fingers.modavd-macro.json) uses `format=modavd-macro`, `schemaVersion=2` and a nonempty `macros` array. The fingers go down at 0 and 40 ms and lift at 120 and 160 ms. Check it with `validate --exchange`.
- Both v2 instance documents and `modavd-keymap` exchange files require a `macros` array with up to 128 entries. Each macro binding has `trigger.type=button` and an action such as `{"type":"macroRef","macroId":"two-fingers"}`. References must resolve within the file and both `viewport` values must match exactly. Standalone macros arrive unbound.
- A macro has an `id`, `name`, `viewport`, `mode`, `reentry=ignore` and `onPress` steps. Each phase requires a touch action, with up to 256 steps across all phases. A running binding ignores further presses. Focus loss, suspension or disconnection cancels the run. Loops and script execution are unsupported.
- With `mode=once`, the press phase runs to completion even after key release. A [press and release macro](testdata/press-release.modavd-macro.json) uses `mode=pressRelease` with an additional `onRelease` array. Choose **Add release phase** to edit and preview each phase independently. A normal key release discards pending press steps, lifts the contacts owned by this run and starts the release phase with empty slots. Cancellation only lifts contacts and skips the release phase.
- `tap` and `hold` take a `slot`, `point` and `durationMs`. A `swipe` uses distinct `from` and `to` positions in place of a point. Coordinates range from 0 to 1. A `wait` takes only a duration. Each timed step takes 1 to 10000 ms, with a combined limit of 60000 ms excluding time spent waiting for the physical key release.
- `touchDown` and `touchMove` take a `slot` and `point`. A `touchUp` takes only a `slot`. The parameterless `releaseMacroTouches` lifts only contacts owned by the current run. Slots 0 to 7 can overlap. Hold each contact for at least 1 ms before moving or lifting it. Only the press phase of a press and release macro can leave contacts down. Every other phase must lift all contacts before it ends.

Confirm the upgrade before the first v2 write. For the CLI, add `--upgrade-v2` to `save`, native `import` or `replace`. Adding, editing or enabling macros requires a paired Next window that reports both `keymap.v2` and `macro.once.v2` in both `execute` and `edit`. Press and release macros also require `macro.pressRelease.v2` in both arrays. Older components cannot read v2. Using v1 alone leaves the format unchanged.

The upgrade saves `modavd-keymap.json.v1-rN.json` beside the document, where N is its previous revision. **Restore v1…** or `restore-v1` saves the current `modavd-keymap.json.v2-rN.json` before restoring the entire pre-upgrade snapshot. A failed backup leaves the current document intact. These backups are instance snapshots. Use export to share profiles.

After a rollback, go to **Key mapping → Macros → Macro editor → Recover from backup…** and choose the backup and macros you want. The manager adds independent copies to the draft and keeps your current profiles and bindings. You can preview or export them offline. Saving to a v1 instance still requires a compatible window and confirmation to back up and upgrade. On the command line, list revisions with `macro-backups`, retrieve the macros with `export`, and pass the result to `import` if needed. Profiles export in v1 format when the library is empty.

If the backup enabled a guest Esc binding and the window cannot confirm Android Back support, cancel and retry with the matching window open or choose **Turn off and restore** (`--disable-mapping` on the command line). This preserves profiles and bindings, clears the active selection and keeps mapping off even after undoing a replacement. Enabling the binding again still requires a compatible window.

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

In an isolated LDPlayer 14.0.39.0 instance, a second binding completed both taps while the first was waiting. With a 2 ms wait after a multi-touch release instruction, the next tap overlapped four active contacts. In a separate test, a tap after an 800 ms wait still occurred while the window was out of focus. ModAVD clears input on focus loss, so these macros remain preview-only.

In the LDPlayer probe, the left and right bracket keys produced 3 and 4 touches when pressed separately. When both keys were held, the later press moved the first three shared touches. Releasing the left bracket first lifted the first three touches. Releasing the right bracket first lifted all four. Both rows remain preview-only.

In the test profile, A and S reference the bracket controls. Releasing either key lifts the touches and then produces another tap. Tests at two host cursor positions showed that the first tap from Q or E follows the cursor. Q then makes 3 touches and E makes 4. After those touches lift, both keys tap the same fixed point. These controls remain preview-only.

The default directional wheel saved by the LDPlayer 14.0.39.0 editor converts to `ldPlayerJoystick`. The source control must be `ClassKeyboardDisc` type 0 with default keyboard settings and four distinct ordinary keys. Conversion calculates the radius in pixels using the source width, then normalizes it to the shorter edge. The full circle must fit within the display. The preview reports out-of-bounds controls, other modes, and unknown settings. Convertible controls with shared keys are omitted as conflicts. The check includes the second key of a chord.

Enabling a profile with `ldPlayerJoystick` requires a ModAVD emulator that supports LDPlayer directional wheels. An older emulator can keep using the current profile with ordinary actions while the imported copy remains unselected. Selecting a profile with the new action pauses mapping. The emulator reports that it cannot read or apply the profile.

Older Managers reject files containing the new action, even when the profile is unselected. They can still read partial imports that contain only existing actions, such as a profile that keeps ordinary buttons after an out-of-bounds wheel is omitted.

Adding, editing or enabling a profile with `guestKey` requires both execution and editing support for the target key. If either is missing, the manager rejects the write and preserves the original file and revision. A windowed launch checks only execution support for the enabled profile.

After downgrading the emulator, select a compatible profile or choose **Disabled** in the manager. Disabling mapping clears the incompatible selection and keeps the profile available for export. If an older document already has mapping disabled with an unsupported profile selected, the manager omits the keymap document from that launch and leaves the file unchanged.

To downgrade the manager itself, first prepare each affected instance. The older CLI validates every profile in the document, including inactive profiles and the replacement backup.

1. With the newer CLI, save the full output of `keymap get <i>` as a separate UTF-8 JSON file, including any `replacementBackup`. Use `keymap export <i> [--profile ID]` to keep separate exchange copies of profiles as needed.
2. In a copy of the full document, remove all `guestKey` bindings or their profiles and remove `replacementBackup`. Select a compatible profile, or set `activeProfileId` to an empty string and `enabled` to `false`. Pass the copy on standard input to the older CLI’s `keymap validate`.
3. Pass the validated copy to the newer CLI’s `keymap save <i> --expect-revision N`, using the draft’s `revision` for N. Read the saved result with the newer `keymap get <i>` and verify it with the older `keymap validate` before switching Managers.

On LDPlayer 14.0.39.0, Q, W, Space, 1, and 2 produced touch holds with three stationary curve points. Native two-point exports had a second timing field of 2 ms for Y, 7 ms for J and U, and 11 ms for I. Each key held its contact for the actual key press. Two-point conversion uses the range bounded by those samples.

In the CLI, pass the source file on standard input. Without an instance number, `preview-import` uses the portable set of actions. With an instance, it checks the running window or, for a stopped instance, the component selected for the next launch. Inspect the result with `keymap capabilities <i>`. Import the same source with the same options and use the instance preview’s `candidateHash` for `CANDIDATE`. If a component change alters the candidate, preview again. For Next, the check also covers the entire source, instance, options and verified window identity. Preview again even if you only changed an omitted row or reopened the window. The Manager wizard passes this hash automatically. A CLI vendor import without `--candidate-hash` uses the portable actions only.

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
