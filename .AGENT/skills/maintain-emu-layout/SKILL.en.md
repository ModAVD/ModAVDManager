# Maintaining the emulator package layout

[简体中文](SKILL.md) | **English**

When adding, moving or reviewing Go code and tests in ModAVDManager's `internal/emu`, find the owner in the [package index](../../../internal/emu/README.md). Read that package's README and the [root file index](../../../internal/emu/ROOT_FILES.md). Trace the caller to identify who decides, who holds the locks and who performs the operation.

## Choose an owner

- Put rules that can be tested with a selected instance, process, path or a few callbacks in an existing package alongside their tests. For example, `boot` owns waits and leases, `shutdown` owns stop order, `hostlaunch` owns host arguments, `disk` checks backing images and `game` tracks game sessions. Keep Classic, Next and platform variants with the relevant feature.
- The root package owns public entry points, instance selection, transactions spanning packages and the binding to a particular process and boot. Extend the relevant entry point first. Look for an existing home for a new switch, platform variant or regression case. Consider a new package when it has a distinct responsibility that can be tested independently.
- Feature packages must not import `emu`. Pass the selected target through and preserve lock order, cancellation, rollback and restart boundaries. Reserve `contract` for protocols shared by multiple packages. Avoid exporting private details to move a test or accumulating business logic in `facades.go`.
- CLI, UI and MCP reach engine operations through `emu`. Check the methods callers use when moving a result type. A type alias can route `status.Text()` directly to a child package. Define the type and public method in the root when necessary. Preserve JSON, error codes and the calling convention.

## Move and verify

1. Move independent tests with their implementations. Group tests that need a real Manager, locks across services or platform backends by responsibility and build constraints. Check filename suffixes, `//go:build`, `go:embed`, working directories and fixtures. Avoid merging unrelated tests into a large file to reduce the file count.
2. Keep [ROOT_FILES.md](../../../internal/emu/ROOT_FILES.md) in sync with the root Go files. Link each file, explain its role and remove obsolete links. Update the relevant package README and link new package READMEs from the [module index](../../../internal/emu/README.md). Search for old paths in scripts and the [architecture exception table](../../../scripts/archcheck/testdata/exceptions.tsv).
3. Run the affected package tests and the checks below from the repository root. The first compares the tree with the indexes. Ownership still needs review. The second checks production dependencies and cross-compilation, including calls through type aliases. Correct dependency violations first. When moving existing exceptions, verify each declaration and platform count. See the [architecture checks](../../../scripts/archcheck/README.en.md) for native Mac coverage.

```sh
go test -count=1 ./scripts/archcheck -run '^TestEmuLayout$'
go test -count=1 -tags=archcheck ./scripts/archcheck -args -targets=linux,windows,darwin-nocgo
```

Follow [AGENTS.en.md](../../../AGENTS.en.md) for repository checks and documentation updates. Explain what still belongs in the root and distinguish native tests from cross-platform checks.
