# Pre-submission checks for the manager

[简体中文](SKILL.md) | **English**

Use this guide to find tests and report results before submitting a change. After changing code, configuration or build steps, follow the [documentation sync guide](../sync-manager-docs/SKILL.en.md) to check both languages.

Run commands from the manager repository root. Inspect the working tree with `git status --short` and the branch commits with `git diff --name-status <base>...HEAD`, using the PR target as the base. Follow the [repository test requirements](../../../AGENTS.en.md#tests) and use the steps below to identify behavior that needs additional coverage.

## Find tests for the change

- **Page scripts**. For a change to the new instance card, run `git grep -n -F draft-card.js -- 'scripts/test_*.mjs'` and check how each test loads the module. `test_create_ui.mjs` imports the card directly, while `test_topbar_ui.mjs` stubs it. To test interactions with the card, run `node --experimental-vm-modules --test scripts/test_create_ui.mjs`.
- **GUI or CLI text**. Run `go test ./internal/i18n -run '^TestCatalog$' -count=1`. Follow the [translation guide](../../../docs/i18n.md) to address missing or obsolete keys, check placeholders and page calls to `t()`, then rerun the test. Omit `-update` for read-only checks because it rewrites catalogs.
- **Dependencies of Go code**. After changing Go code, run `go test -count=1 -tags=archcheck ./scripts/archcheck -args "-targets=linux,windows,darwin-nocgo"`; a plain `go test ./...` does not include it. If it fails, see [Engine dependency checks](../../../scripts/archcheck/README.en.md).
- **Cross-platform Go code**. Set `GOOS` and `GOARCH` in a separate process for each cross-check so the environment stays clean for native tests. Report `go vet` results by target and list tests executed on the host separately.

## Report verification

Scan the repository with `python -B -I -X utf8 scripts/privacy.py . --allowlist scripts/privacy-allowlist.json`. Check staged changes with `git diff --cached --check` before committing.

Follow the [PR template](../../../.github/pull_request_template.md) to record the environment, commands, results and gaps. Distinguish requests simulated in page tests from operations on a real instance. Reference the main repository issue on its own line with `Refs ModAVD/ModAVD#<number>`.
