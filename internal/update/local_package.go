package update

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/jsonord"
)

// maxManifestBytes bounds the manifest read from a local package before anything is unpacked.
const maxManifestBytes = 16 << 20

// windowsPackage is the package suffix of the platform whose local packages go through prepareLocal.
const windowsPackage = "win-x64"

// localPackage reports that the caller named a package on disk (--package, --sha256) instead of a source.
func (u *Updater) localPackage() bool { return u.Opt.PackagePath != "" || u.Opt.PackageSHA256 != "" }

// prepareLocal stages the Windows package the caller downloaded, without asking any source. What a release note says
// (version, minimums, engine kind) comes from the package's manifest; staging and the swap check it as usual.
func (u *Updater) prepareLocal(ctx context.Context, st *Status) error {
	if u.Opt.PackagePath == "" || u.Opt.PackageSHA256 == "" {
		return errs.New(errs.Usage, "本地更新必须同时指定 --package ZIP 和 --sha256 HEX")
	}
	want := strings.ToLower(u.Opt.PackageSHA256)
	if !sha256Hex.MatchString(want) {
		return errs.New(errs.Usage, "--sha256 要给 64 位十六进制摘要")
	}
	path, err := filepath.Abs(u.Opt.PackagePath)
	if err != nil {
		return errs.Wrap(errs.Usage, err, "无法读取本地更新包")
	}
	r, err := localRelease(path, want)
	if err != nil {
		return err
	}
	if !u.onChannel(r.version) {
		return packageError("本地包是预览版，这个根目录现在只用正式版")
	}
	if !u.Offers(r.version) {
		return packageError("本地包的版本（%s）不比装着的新", r.version.Display())
	}
	if err := u.releaseChecks(ctx, r); err != nil {
		return err
	}
	if err := u.checkSpace(); err != nil {
		return err
	}
	if r.nextOnly {
		if _, err := u.checkKnownClassicSource(ctx, retainedFull); err != nil {
			return err
		}
	}
	return u.stage(ctx, r, st)
}

// localRelease describes the zip at path, whose SHA-256 must be want.
func localRelease(path, want string) (*release, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errs.New(errs.Usage, "无法读取本地更新包")
	}
	sum, err := hashFile(path)
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法读取本地更新包").WithOutput(err.Error())
	}
	if sum != want {
		return nil, packageError("本地更新包的 SHA-256 和指定的不一致")
	}
	zr, closer, err := openZip(path)
	if err != nil {
		return nil, err
	}
	defer closer.Close()
	var m *jsonord.Obj
	for _, f := range zr.File {
		if f.Name != manifestName {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			break
		}
		b, err := io.ReadAll(io.LimitReader(rc, maxManifestBytes))
		rc.Close()
		if err != nil {
			break
		}
		if v, err := jsonord.Parse(trimBOM(b)); err == nil && v.Kind() == jsonord.Object {
			m = v.Obj()
		}
		break
	}
	if m == nil {
		return nil, badUpdateArchive("本地更新包里没有有效的清单")
	}
	version, ok := ParseVersion(manifestString(m, "version"))
	if !ok {
		return nil, badUpdateArchive("本地更新包里没有有效的清单")
	}
	files, err := manifestFiles(m)
	if err != nil {
		return nil, err
	}
	// The source name only labels state.json's target; with no URL nothing is fetched from it.
	return &release{source: SourceGitHub, tag: version.String(), version: version,
		minAutoMAS: strings.TrimSpace(manifestString(m, "min_automas")),
		minUpdater: strings.TrimSpace(manifestString(m, "min_updater")),
		nextOnly:   packageNextOnly(m, files), assetName: filepath.Base(path), size: info.Size(), sha256: want,
		localPath: path}, nil
}
