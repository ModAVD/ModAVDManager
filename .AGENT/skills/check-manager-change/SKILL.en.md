# Pre-submission checks for the manager

[简体中文](SKILL.md) | **English**

Run commands from the manager repository root. Inspect the working tree with `git status --short` and the branch commits with `git diff --name-status <base>...HEAD`, using the PR target as the base. Follow the [repository test requirements](../../../AGENTS.en.md#tests) and use the steps below to identify behavior that needs additional coverage.

## Find tests for the change

- **Page scripts**. Search `scripts/test_*.mjs` for the module name. For a change to the creation form, try `git grep -n -F forms.js -- 'scripts/test_*.mjs'`. One match, `node --test scripts/test_engine_ui.mjs`, covers engine selection. Check whether each match loads the module or stubs it before choosing an interaction to test.
- **GUI or CLI text**. Run `go test ./internal/i18n -run '^TestCatalog$' -count=1`. Follow the [translation guide](../../../internal/i18n/README.md) to address missing or obsolete keys, check placeholders and page calls to `t()`, then rerun the test. Omit `-update` for read-only checks because it rewrites catalogs.
- **Cross-platform Go code**. Set `GOOS` and `GOARCH` in a separate process for each cross-check so the environment stays clean for native tests. Report `go vet` results by target and list tests executed on the host separately.

## Report verification

Scan the repository with `python -B -I -X utf8 scripts/privacy.py . --allowlist scripts/privacy-allowlist.json`. Check staged changes with `git diff --cached --check` before committing.

Follow the [PR template](../../../.github/pull_request_template.md) to record the environment, commands, results and gaps. Distinguish requests simulated in page tests from operations on a real instance. Reference the main repository issue on its own line with `Refs ModAVD/ModAVD#<number>`.
