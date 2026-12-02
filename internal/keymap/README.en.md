# Keymap documents

Each instance has one `avd/mas_<i>.avd/modavd-keymap.json`. Renaming the instance leaves the path intact, and cloning the instance copies the document. A missing file starts at revision 0 with no profiles and mapping disabled.

Use `modavd --root <root> keymap` followed by one of these actions. Pass input files to standard input as UTF-8 JSON. The output is a single UTF-8 JSON object by default. Add `--json` for the standard CLI result envelope.

| Action | Input | Output |
| --- | --- | --- |
| `version` | | Supported `schemaVersion` and `maxBytes` |
| `validate [--exchange]` | Instance document, or exchange file with `--exchange` | Validated object |
| `get <i>` | | Instance document |
| `save <i> --expect-revision N` | Full draft with revision N | Saved document |
| `import <i> --expect-revision N` | Exchange file | Saved document with new profile and binding IDs |
| `replace <i> --expect-revision N --profile ID` | Exchange file containing one profile | Saved document with a backup of the old profile |
| `undo-replace <i> --expect-revision N` | | Saved document with the old profile restored |
| `export <i> [--profile ID]` | | Exchange file containing all profiles, or one selected profile |

Use the revision from the last read or successful write for `N`. Each successful write advances the revision by one. A concurrent change returns exit code 5 with reason `revision_conflict` in the JSON error details. Reload the document before applying the draft again. The instance file records the requested settings. The emulator window reports the revision actually applied.

Import creates independent copies and adds a suffix to colliding names. It leaves the current selection and enable setting intact. Replace preserves the target ID, creates new binding IDs, and disables mapping when the target was selected. Undo restores that profile in a new revision. The next successful write consumes or replaces the one backup.

## Version 1 fields

An instance document has `schemaVersion`, `revision`, `activeProfileId`, `enabled`, and `profiles`. An empty `activeProfileId` means no selection. `showHints` and `hintOpacity` are optional on input and default to false and 0.75. Replacement adds an optional `replacementBackup` with `profile` and `replacedRevision`. The CLI manages this backup and never uses a backup submitted in a draft.

An exchange file has `format: "modavd-keymap"`, `schemaVersion: 1`, and a nonempty `profiles` array. [Example exchange file](testdata/example.modavd-keymap.json). It carries the mapping definitions only. Native import expects this format.

Each profile has an `id`, a `name`, a `viewport`, and `bindings`. `application.packageName` is optional metadata for classification. The viewport has `displayId: 0`, `width` and `height` in content pixels, and `rotation` in clockwise degrees (0, 90, 180, or 270). Each binding has its own `id`, `trigger`, and `action`.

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
| `joystick` | `center` and `radius`. Use with a `directional` trigger |
| `systemKey` | `key` is `BACK` or `HOME` |

Points are two-element arrays `[x, y]` with values from 0 to 1 across the content area. The joystick radius is a fraction of the shorter content edge, greater than 0 and at most 0.5. The full circle must fit in the reference viewport. Durations are whole milliseconds from 1 through 10000. An isolated modifier tap supports one-shot actions. An immediate modifier hold requires `hold` and conflicts with any combination using that modifier. Windows-reserved combinations are invalid.

The file limit is 8 MiB, with up to 128 profiles and 256 bindings per profile. IDs use 1 to 64 ASCII letters, digits, underscores, or hyphens. Profile names have up to 128 Unicode characters. Viewport width and height are positive integers up to 16384.
