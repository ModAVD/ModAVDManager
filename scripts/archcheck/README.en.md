# Engine dependency checks

[Simplified Chinese](README.md) | **English**

Run from the repository root. The first command runs isolated fixtures and a layout check. The second also inspects production builds for three targets and requires a native Apple Silicon Mac.

```sh
go test -count=1 ./scripts/archcheck
CGO_ENABLED=1 go test -count=1 -v -tags=archcheck ./scripts/archcheck
```

Append `-args -targets=darwin` to inspect just the Mac build or `-args -targets=linux,windows` for the two amd64 cross targets. The test binary always runs on the host. The cross builds disable cgo and provide no Windows or Linux runtime coverage. Normal tests omit graph collection unless built with `archcheck`. That tag selects the test entry point. Extra build tags for the production graph come from `GOFLAGS`.

The default run also builds exports for all packages including tests with `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0`. This catches tests that reference code excluded by build constraints. Append `-args -targets=darwin-nocgo` to run only this check. It never executes the cross-compiled code.

## Acceptance criteria

- `TestEmuLayout` compares the [emu root file index](../../internal/emu/ROOT_FILES.md) with Go files for all platforms, including tests. The [package index](../../internal/emu/README.md) should link the README of each immediate Go subpackage. Run it separately with `go test ./scripts/archcheck -run TestEmuLayout`.
- Darwin checks report `uname -m`, the Go host and target, cgo, toolchain and SDK. Setting GOOS for cross-compilation cannot qualify. Cross builds verify GOOS, GOARCH and CGO_ENABLED for each target. Check the original source sets for `macos`, `posix/generation`, `posix` and `adb`, including `proc_darwin.go` in `CgoFiles` and `identity_posix.go` in `GoFiles`.
- Decode each object from `go list -deps -export -json ./...`. Read compiler exports from the same build. Missing imports, incomplete packages and production sources without exports fail the check, except for the built-in unsafe package. Follow only `Imports` and count test imports separately. Check executable dependency closures and `go.mod` for gRPC and protobuf. For a transitive external dependency, report the local import that introduced it and the full path.
- CLI, UI and MCP must go through `emu` for engine operations. Check direct and transitive reverse dependencies. Use target export data to resolve symbols and methods from packages that expose both data and operations. Parse only original `GoFiles` and `CgoFiles` of the main module. Checks for host probes and preview reads cover aliases, dot imports, initializers and function values. Dynamic environment keys and forwarded readers require individual review.
- Sections in the [exception table](testdata/exceptions.tsv) state the migration stage and reason. The `adapter` sections identify retained system entry points. Each row matches a file, declaration and symbol with exact counts for Darwin, Linux and Windows in that order. Review additions, moves and reductions. Remove migrated entries. Avoid package-wide exemptions and automatic regeneration.

The check leaves the checkout intact and never starts an emulator. Run native vet, tests and race detection on affected packages separately. Report hosted Mac coverage independently.

For pull requests and the merge queue, Ubuntu checks the Linux and Windows graphs, vets Darwin without cgo and compiles that target including tests. The macos-15 job checks only native Darwin with cgo and skips the merge queue. It is also skipped for documentation-only changes and for PRs whose only code changes are `_windows.go` / `_linux.go` files (tests included), `scripts/test_*.py`, `scripts/test_*.mjs`, `tests/guards/test_*.py` (direct children only) or `tests/verify/test_verify_compact_process.py` (see `scripts/ci_scope.py`).

```sh
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go vet ./...
```
