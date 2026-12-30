# Keymap documents

[简体中文](README.md) | **English**

See the [keymap specification](../../docs/protocols/keymap.en.md) for file formats, CLI usage and compatibility rules. This page covers window integration and editor behavior.

## Window integration

[Capability checks](capabilities.go) and the [window session](window_session.go) determine which actions the window can execute or edit. The CLI entry point is in [keymap.go](../cli/keymap.go).

When launching a windowed instance, the manager and CLI pass its root, instance index, and absolute document path in `MODAVD_KEYMAP_MANAGED_CONTEXT`. The editor saves to the instance when all three match the current launch settings. When a standalone snapshot is selected, the settings differ, or an older manager omits the ownership context, the new emulator can still read the profile and **Save a copy** of edits. Restart the instance with the matching manager to save directly to it.

With a matching new manager and Next window you can start with a guest-key profile selected. The manager passes a per-launch identifier in `MODAVD_KEYMAP_NEXT`. The window pauses mapping, reports its capabilities and requests a validated document through the bundled CLI's `window-load` callback. The callback checks the window, document and running engine process. If the initial handshake fails, the window retries the read once after 250 ms. Mapping stays paused during verification. Writes are never retried automatically. Pausing, reconnecting or opening a new window invalidates older callbacks. The manager compares the saved revision with the window state when the page opens, when it gets the focus again and after each save. Older windows only show the applied revision in the window itself.

In Classic, capabilities come from the running window’s report (`live`) or the `.mdkey` section of the QEMU executable for the next launch (`offline`). The source is `unknown` if the manager cannot determine it. The manager ignores additional top-level fields in both capability records. Instance documents and exchange files still reject unknown fields. For the new engine, the manager only accepts a report from this launch of the verified window program (`fishtank.exe`). It checks the window process record, the report’s PID, creation time, instance and document, and the protocol property on the current main window. An absent or mismatched report returns `unknown`; a stopped instance returns `offline` without claiming capabilities. The `.mdkey` section shared by the classic engine and older window programs does not prove new-engine support. With an older window that cannot pair, disable mapping if the selected profile uses extended keys, `guestKey` or `swipeToCursor`. If it is already disabled but still selected, choose **Clear selection**. The profile stays available. Reopen the window. Once the window confirms support, you can import, edit and enable these profiles. This restriction does not apply to `systemKey` with `BACK`. Without confirmation the window still opens and leaves the original file intact. An unreadable or invalid document is not passed to the window; the Manager logs why and keeps the original file.

**Swipe to cursor** requires support on both sides. The window reports `swipeToCursor.v1` only when the manager lists it in the `features` array of `MODAVD_KEYMAP_NEXT`. Loading the selected profile checks `execute`. Adding, editing or enabling a profile also checks `edit`. This action in an unselected profile does not prevent other profiles from loading.

## Version 1 fields

[Read the specification](../../docs/protocols/keymap.en.md#version-1-fields)

The [model](model.go) defines the fields. [Validation](validate.go) checks the content and the [store](store.go) handles revisions and writes.

On Windows, open **More → Key mapping** in the instance settings to manage profiles even when the instance is off. Each change is saved at once and can be undone from the status line. If the window editor or the CLI has changed the document meanwhile, the manager reads it again and applies the change to the new revision; when the profile in question differs, nothing is written and you are asked to try again. A native file that needs the upgrade, has another reference display, or holds macros, several profiles, guest keys or **Swipe to cursor** actions is listed before it is imported. Import adds copies and the enabled profile stays the same. Click **⋯** beside a profile and choose **View positions** to check each contact, joystick range or swipe direction on the reference display. **Swipe to cursor** shows just the start point. The endpoint depends on the cursor position when you press the key. System navigation keys show only their action. Use the editor in the emulator window to check positions and see which profile is in effect.

With mapping enabled in a paired window, press the square stop button beside the keyboard icon to stop all mapped input. The stop lasts for this window session and survives reloads and guest reconnects. Choose **Resume mapping** in the window’s **Key mapping** editor, close the editor and press a key again to continue. The saved activation state stays unchanged.

## Native macros in version 2

In the window’s macro editor, select **Once** to change how a macro runs. Hold to repeat stops on release. Toggle repeat stops on the next press. The interval defaults to 100 ms. You can limit the run count or total duration. A single run can restart when pressed again. Remove any release phase before switching modes. Use **More** to insert Android Back or Home. The Manager macro editor offers the same settings. Preview shows one iteration of touches and sends no system keys.

[Read the specification](../../docs/protocols/keymap.en.md#native-macros-in-version-2)

See [macro validation](macro.go) and [upgrades, backups and recovery](macro_store.go).

In Next, use **Key mapping → Macros** to create, copy, export and delete macros, remove steps, or import macros from a native file. Click the key on the right, then press and release a key to set the trigger in the current profile. Everything else is in the **Macro editor**. Focus a coordinate field and click the reference display to pick a point. Scrubbing the timeline and previewing only draw contacts. Bind the macro to a profile with a matching display or create a new profile with the same name. Choose **Capture key**, press and release the main key, then select **Bind** to confirm the shortcut. The modifiers are read at key-down. Losing focus cancels capture. Select the middle, right or side mouse buttons from the list. Unbinding keeps the macro. In the editor, remove all references before deleting it; deleting it on the **Macros** page removes its bindings as well and can be undone. Editing a shared macro affects every profile that uses it.

In the macro editor, use **Extract tap sequences…** to create standalone macros from existing `sequence` bindings. **Import macros…** can also extract them from a v1 file. The original keys, positions and waits stay intact. Each new macro uses slot 0 and needs a separate binding. Each timeline row represents one slot. Click or drag to view the contacts at a specific time. An arrow marks a contact held until key release.

**Edit instructions…** and the step table share one set of actions. Enter one instruction per line, with coordinates from 0 to 1. The table shows percentages. For example, `tap 0 0.3 0.6 40` taps at (30%, 60%) for 40 ms using slot 0. Blank lines do not count as steps. **Apply to steps** validates the input before replacing the steps. You can undo and redo edits. The instance stores only the resulting steps.

## Vendor import

[Read the specification](../../docs/protocols/keymap.en.md#vendor-import)

See [source discovery](discovery.go) and [vendor preview and conversion](vendor.go).

For Next, the [instance preview](instance_preview.go) checks the complete source, instance, options and verified window identity when matching a candidate. Preview again after reopening the window.

**Import from another emulator** shows how many keys can be imported and which are not supported. **Conversion details** opens the full preview, which can be filtered by key or conversion result. Filtering leaves the import selection unchanged. Choose **Paste LDPlayer macro** to inspect a single macro and click a diagnostic to locate its source line. Load the entire LDPlayer profile to check for key conflicts, missing references or cycles. Pasted text never writes to an instance. Select a numbered reference to jump to the corresponding row. In Next, **Export report** lists results, row numbers, diagnostics and referenced rows for the entire profile. It omits bindings, coordinates, vendor macro text, file paths and import hashes.

### LDPlayer observations

In an isolated LDPlayer 14.0.39.0 instance, a second binding completed both taps while the first was waiting. With a 2 ms wait after a multi-touch release instruction, the next tap overlapped four active contacts. In a separate test, a tap after an 800 ms wait still occurred while the window was out of focus. ModAVD clears input on focus loss, so these macros remain preview-only.

In the LDPlayer probe, the left and right bracket keys produced 3 and 4 touches when pressed separately. When both keys were held, the later press moved the first three shared touches. Releasing the left bracket first lifted the first three touches. Releasing the right bracket first lifted all four. Both rows remain preview-only.

In the test profile, A and S reference the bracket controls. Releasing either key lifts the touches and then produces another tap. Tests at two host cursor positions showed that the first tap from Q or E follows the cursor. Q then makes 3 touches and E makes 4. After those touches lift, both keys tap the same fixed point. These controls remain preview-only.

On LDPlayer 14.0.39.0, Q, W, Space, 1, and 2 produced touch holds with three stationary curve points. Native two-point exports had a second timing field of 2 ms for Y, 7 ms for J and U, and 11 ms for I. Each key held its contact for the actual key press. Two-point conversion uses the range bounded by those samples.
