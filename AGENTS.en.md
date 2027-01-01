# ModAVDManager maintenance rules

[简体中文](AGENTS.md) | **English**

<!-- AGENTS.md and AGENTS.en.md match section by section: if you change one, change the other in the same PR. AI tools only read AGENTS.md on their own. -->

The general rules for contributing, branches, commits, privacy and releases are in the ModAVD main repository's [AGENTS.en.md](https://github.com/ModAVD/ModAVD/blob/main/AGENTS.en.md). This file only adds what is specific to the manager repository.

## Layout

- `main.go` at the top is the entry point of the CLI and MCP server `modavd.exe`, `cmd/modavd-gui/` that of the GUI manager `ModAVD.exe`, `cmd/modavd-proxyd/` is the per-app proxy installed into instances (the guest half, Linux), and `cmd/modavd-preinit/` is the small program that Android 17 runs first when it boots (guest side, Linux). `internal/` holds their implementation, one package per folder. The [package table in the development guide](docs/en/development.md#internal-packages-internal) says what the main ones do; for the others, run `go doc ./internal/<package>`.
- When adding, moving or reviewing `internal/emu` code or tests, follow the [emulator layout workflow](.AGENT/skills/maintain-emu-layout/SKILL.en.md) to choose a package and check root responsibilities, indexes and dependencies.
- `build.ps1` builds (output `out\tools\modavd.exe`, `out\ModAVD.exe`), `changelog.d/` keeps the release note lines (see `changelog.d/README.md`), and `scripts/` holds the Node tests of the page scripts, the repository checks and the measurement scripts.
- `tests/guards/` holds the download and resolution mutation checks and their offline tests. See the [development guide](docs/en/development.md) for commands.
- `tests/verify/` holds the Windows disk compaction checks and their offline tests. See the [compaction contract](docs/protocols/COMPACT.md) for commands.
- Put usage and development guides in `docs/zh/` and `docs/en/`. Document a single package in its own README. Keep design documents and [restrictions on the use of manager icons](docs/architecture/ui-assets.md) in `docs/architecture/`. The documents already directly in `docs/` (translation guide, interface text, component releases) stay where they are.
- Put protocols, file formats and other contracts shared by several parts of the code in `docs/protocols/`. Keep the [macOS update package contract](docs/macos/MACOS.en.md) in `docs/macos/` and the HTTP API in `internal/ui/API.md` and `API.en.md`.
- Upgrade Wails v3 separately from the monthly Go module dependency update, then go through [Checks after a Wails upgrade](docs/en/development.md#checks-after-a-wails-upgrade).

## Tests

Shared skills live in `.AGENT/skills/<name>/SKILL.md`. When preparing a manager change, use the [pre-submission checks](.AGENT/skills/check-manager-change/SKILL.en.md) to select tests for the affected code and report the results.

- For Go changes run at least `go vet ./...` and `go test ./...`, and `gofmt -l .` must print nothing. Then run `go vet ./...` with `GOOS=darwin GOARCH=arm64` and with `GOOS=linux GOARCH=amd64`; with `GOOS` set, run only `go vet`, not `go test`.
- For Go changes also run the dependency check: `go test -count=1 -tags=archcheck ./scripts/archcheck -args "-targets=linux,windows,darwin-nocgo"`. CI runs it, and a plain `go test ./...` does not include it. If it fails, see [Engine dependency checks](scripts/archcheck/README.en.md).
- On Windows, CI (`.github/workflows/ci.yml`) also runs some of the Node tests in `scripts/`, `build.ps1`, the privacy scan and the Python script tests; on macOS and Ubuntu it runs `go vet` and `go test`. If you change page scripts in `internal/ui/web/` or in the phone page `internal/ui/phone/web/`, run the matching `node --experimental-vm-modules --test scripts/test_*.mjs` locally.
- When a pull request's checks fail by chance, because of the network or a runner, a member of the organization can comment `/rerun` (nothing else) on the pull request: the failed and canceled jobs of the current commit run again, without write access. Read the log first and make sure your change is not the cause.
- For changes to the Windows GUI, updates, signing and problem reports, say in the PR which checks you actually ran.
- Use the [PR template](.github/pull_request_template.md) to distinguish simulated tests from real instance results. For engine, window or existing instance changes, cover compatibility with older versions, release order for companion PRs and recovery after an interrupted upgrade.

## Working

- Scripts and tests use a temporary root folder; they never read a production root folder or real user data.
- A manager change that users can see adds `changelog.d/<name>.<feat|fix|change|remove>.md` in the same PR, with two lines: Chinese, then English.
- The Chinese text the manager and the CLI show is the translation key: when you add or change a Chinese string, add its English translation as described in the [translation guide](docs/i18n.md) (`TestCatalog` checks this).
- Switches for people go into the instance's `modavd.toml`. Do not add an environment variable that users have to set, and do not ask anyone to set one in documentation, messages or issue replies. When the engine or the window only reads a variable, the manager reads `modavd.toml` and passes it on (`internal/instsettings/next_env.go`). Give a switch a name people can understand, say in its comment when to change it and what happens then, and default it to `auto`. Variables that only tests and builds use, and common system ones such as `HTTPS_PROXY`, are not covered.
- The page's texts are in one file, `internal/ui/web/js/copy.js`, written as `docs/ui-text.md` says (what a rule can check, `scripts/test_copy.mjs` checks); its colours are only in `internal/ui/web/tokens.css`. Dialogs that have not been rebuilt yet still carry their texts themselves: move them over when you rebuild one.
- The phone page keeps its own texts and colours: its Chinese and English are both in `internal/ui/phone/web/js/copy.js`, not in the translation catalog, and the Chinese follows `docs/ui-text.md` too. Change colours in `internal/ui/web/tokens.css` first, then copy them to `internal/ui/phone/web/css/tokens.css`. `scripts/test_phone_copy.mjs` and `scripts/test_phone_page.mjs` check both.
- After changing code, configuration or build steps, follow the [documentation sync workflow](.AGENT/skills/sync-manager-docs/SKILL.en.md) before handoff. Check and update affected instructions without waiting for a separate request. If no docs need updating, explain why.
- Change both files of a Chinese / English document pair (`X.md` and `X.en.md`, or matching pages under `docs/zh/` and `docs/en/`) together.
- `scripts/privacy.py` is byte for byte the same as in the ModAVD main repository (CI checks this): change them in ModAVD first. Only `scripts/privacy-allowlist.json` belongs to this repository.

## Manager releases

- Keep manager version M separate from ModAVD package version B. The home page and update prerequisite use the selected root's B; the CLI, MCP, GUI and download User-Agent use the running program's M. Full packages may reuse a manager. Never change M, resources or signatures to follow B.
- Release from a canonical `vX.Y.Z` manager tag on a commit already in the organization's `main` history. Release builds inject M into disposable snapshots and regenerate both Windows resources there. Do not bump the development baseline for every release, push test tags or create test Releases.
- Windows x64 must pass its two clean builds; validate macOS ARM64 and Linux x64 separately and report missing platforms. Verify the uploaded files against `SHA256SUMS.txt`. See the [operator guide](docs/component-release.en.md) for the release and same-tag retry.
