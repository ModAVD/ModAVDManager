# Manager component releases

[中文](component-release.md) | [English](component-release.en.md)

A manager version **M** identifies the GUI and CLI, not an installed ModAVD bundle **B**. A new component release does not update anyone's bundle. The numeric value checked into `internal/buildinfo/buildinfo.go` is a development default, not evidence that a release exists.

## Release and retry

1. Merge and review the code first. The ordinary entry point is a new canonical `vX.Y.Z` tag on a commit already in the organization's `main` history. Independent manager releases start at 1.0.0; 0.x remains the legacy archive format. Each number must be 0–65535 without leading zeroes. A failed, unpublished tag still occupies its number. Never move or delete it.
2. The read-only gate verifies the tag, its peeled commit, main ancestry and increasing numeric version. It reads the **previous final manager Release** (not the last occupied tag) for the bilingual changelog. It also checks that `scripts/macos-builder.sha` contains an exact ModAVD builder commit already in that repository's main history. Without that pin, the first independent release is blocked, even if macOS is disabled.
3. Windows x64 is mandatory. macOS arm64 and experimental Linux x64 build in parallel by default. Only independently accepted ZIPs enter the release. A failed optional build is named in the notes; a build declared accepted but missing its ZIP or failing digest verification stops publication. An omitted Mac archive cannot be replaced with Windows or an older manager. The macOS component uses only an ad-hoc integrity signature, not Developer ID or notarization.
4. If an optional runner remains queued, **cancel the original run and verify that no Release exists**. Dispatch the `release` workflow **from main**, specifying its existing `tag` and changing only `build_macos` or `build_linux` to false as needed. Do not retry with a different tag or build the current main. A completed Release is immutable; do not append or replace files.
5. The final job is the only one with write permission. It consumes only this tag run's accepted ZIPs, recomputes the sorted LF `SHA256SUMS.txt`, publishes against the existing tag, then checks the remote tag and the exact names, sizes and digests reported for all uploaded assets. Protect release tags and review workflow changes. As with other tag workflows, a repository administrator's ability to replace workflow code is outside a workflow's trust boundary.

## Rebuild or preview without publishing

Use the manager commit named by the tag, the exact Go toolchain line from its `go.mod`, Python 3.11+ and fresh output paths. Fetch the original tags while cloning; a checkout of an arbitrary branch is not a reconstruction. The following examples take an **existing** tag; they do not push one.

Windows x64 (PowerShell 7):

```powershell
$tag = 'v1.0.0' # example; use the actual published tag
git checkout --detach $tag
$rev = git rev-parse HEAD
$m = $tag.Substring(1)
./scripts/component-release.ps1 -Version $m -SourceSHA $rev -OutputZip "../ModAVDManager-$m-win-x64.zip"
```

The two detached build worktrees have independent Go caches. Each receives M before Windows resources are generated. Both archived EXEs execute their version endpoints, both numeric and text resource fields are checked, and the two EXE pairs and ZIPs must hash identically. No changed resources are committed.

Linux x86-64, Ubuntu 24.04 with the workflow's build packages, Xvfb and passwordless `sudo chroot` for the library-free CLI test:

```sh
tag=v1.0.0 # example
git checkout --detach "$tag"
rev=$(git rev-parse HEAD); m=${tag#v}
python3 -B -I scripts/build_component.py linux-x64 --version "$m" --revision "$rev" --output "../ModAVDManager-$m-linux-x64.zip"
```

The component includes the native GTK GUI, standalone CLI, licenses and short [launch instructions](../scripts/linux-component-readme.txt), not a full SDK. It verifies the extracted pair, displays a native window and exercises the browser handoff under Xvfb. It does not boot an emulator or certify a hardware desktop session.

macOS Apple Silicon, Python 3.11+, Xcode command line tools and the tag's Go toolchain: check out the **exact** commit in `scripts/macos-builder.sha` in a separate ModAVD clone. From a clean manager tag checkout:

```sh
tag=v1.0.0 # example
git checkout --detach "$tag"
rev=$(git rev-parse HEAD); m=${tag#v}
git -C ../ModAVD checkout --detach "$(cat scripts/macos-builder.sha)"
python3 -B ../ModAVD/ports/macos/manager/build.py --component-tag "$tag" --source "$PWD" --revision "$rev" --output "../ModAVDManager-$m-macos-arm64.zip"
```

A code PR exercises the same build and packaging paths at its actual head using a synthetic local tag in a disposable clone. Downloads have Actions artifact names prefixed with `preview-`; their ZIP layout matches the release. For that preview only, the same full builder SHA may instead be the current head of an open PR targeting ModAVD/ModAVD's main. An old head, different target or moving ref does not qualify. After a squash merge, change the pin to the actual commit on main. PR previews cannot publish. Run `python -B -I -X utf8 scripts/test_component_release.py` for offline identity, retry, checksum and fake-publication cases. A preview or a green component build is not a bundle release.

When a PR needs both a macOS preview and native tests, `release.yml` packages the PR head first, then runs `go vet`, Darwin dependency checks and `go test` on the merge commit in a separate directory on the same `macos-15` runner. Test-only runs use a standalone `portable (macos-15)` job. If `assemble` reports no recorded start, check the runner queue and job annotations. A missing start record alone cannot establish a build failure or runner shortage.

The macOS PR also uploads `preview-macos-manager-reuse`. Its JSON records the same real signed component installed in two bundle-version manager layouts using the pinned packager; it is not a full simulator bundle or an SDK download. The main repository tests full assembly separately with its isolated SDK fixtures. Neither the JSON nor any fixture is a Release asset.

Only a PR preview captures the Manager homepage from its unpacked ZIP. `preview-linux-manager-screenshot` shows the GTK/WebKit window on a private Xvfb display with an empty root. `preview-macos-manager-screenshot` uses only synthetic package/core version records, not an SDK. It distinguishes a local Chrome app-mode window, a page-only capture, or an explicit capture failure. No full desktop, browser profile or Release asset is uploaded; neither image tests an emulator.
