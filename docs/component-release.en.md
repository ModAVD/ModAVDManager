# Manager component releases

[中文](component-release.md) | [English](component-release.en.md)

The manager version **M** and the ModAVD package version **B** count separately, and a manager release does not update an installed package. The version in `internal/buildinfo/buildinfo.go` is only used by development builds; do not change it for a release.

Component builds stamp the version in a temporary source copy. Tag pushes and manual release retries also set `ReleaseBuild` to `true` so usage reports can distinguish release builds from development builds. PR previews and local source builds keep `false`.

## Release

1. Merge the code into the organization's `main`.
2. Tag a commit on `main` as `vX.Y.Z` and push the tag to the organization's repository:

   ```sh
   git tag vX.Y.Z <commit>
   git push <organization remote> vX.Y.Z
   ```

3. Wait for the [release workflow](../.github/workflows/release.yml). It builds and validates the ZIP of each platform, writes the bilingual notes and `SHA256SUMS.txt`, and publishes the Release.

- The version must be greater than every existing tag. Each number is 0 to 65535 without leading zeros.
- A pushed tag occupies its version even if the release fails. Do not move or delete tags. If the fix needs a code change, merge it and release under a new version.
- `scripts/macos-builder.sha` must hold a full commit that is already in ModAVD's `main`. Without it no release is possible, even with the macOS build turned off.
- If the Windows x64 build fails, nothing is published. If macOS arm64 or Linux x64 fails, the release goes ahead and the notes name the missing platform.
- The bilingual notes cover the `changelog.d/` entries added since the last published manager Release.
- Published files cannot be added or replaced afterwards.
- The macOS file has only an ad-hoc signature, without Developer ID signing or notarization.
- The Linux file has two GUI programs. `modavd-gui` has the GTK window and needs WebKitGTK 4.1 to start, even with `--no-window`. `modavd-gui-browser` does not depend on GTK. ModAVD's Linux full package brings FlutterUI and must ship `modavd-gui-browser` under the name `modavd-gui`: otherwise users without WebKitGTK could not open the manager after an update.

## When a platform is stuck

1. Cancel the original run and check that the tag has no Release yet.
2. Run the `release` workflow by hand from `main`. Enter the original tag in `tag`, and set `build_macos` or `build_linux` to false for the stuck platform.

## Rebuilding locally

You need Python 3.11 or later, the Go version of the `toolchain` line in `go.mod`, and a clone with its tags. The output file must not exist yet.

Windows x64 (PowerShell 7). The script builds once in each of two separate worktrees, and both EXEs and ZIPs must be byte-identical:

```powershell
$tag = 'v1.5.0'
git checkout --detach $tag
$rev = git rev-parse HEAD
$m = $tag.Substring(1)
./scripts/component-release.ps1 -Version $m -SourceSHA $rev -OutputZip "../ModAVDManager-$m-win-x64.zip"
```

Linux x64. Use Ubuntu 24.04, install the packages listed in the `linux` job of [release.yml](../.github/workflows/release.yml), and allow `sudo chroot` without a password:

```sh
tag=v1.5.0
git checkout --detach "$tag"
rev=$(git rev-parse HEAD); m=${tag#v}
python3 -B -I scripts/build_component.py linux-x64 --version "$m" --revision "$rev" --output "../ModAVDManager-$m-linux-x64.zip"
```

macOS arm64. You need Apple Silicon and the Xcode command line tools, with a ModAVD clone next to this one:

```sh
tag=v1.5.0
git checkout --detach "$tag"
rev=$(git rev-parse HEAD); m=${tag#v}
git -C ../ModAVD checkout --detach "$(cat scripts/macos-builder.sha)"
python3 -B ../ModAVD/ports/macos/manager/build.py --component-tag "$tag" --source "$PWD" --revision "$rev" --output "../ModAVDManager-$m-macos-arm64.zip"
```

## Pull request previews

Code pull requests build the ZIPs of the affected platforms with the same steps and attach screenshots of the manager's home page on Linux and macOS. Actions artifacts whose names start with `preview-` are test builds and are not published.

In a pull request, `scripts/macos-builder.sha` may point to the current head of an open pull request that targets ModAVD's `main`. Once that one is merged, change it to the commit that actually landed on `main`.

To test the release scripts offline:

```sh
python -B -I -X utf8 scripts/test_component_release.py
```
