package framegen

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/jsonord"
)

// Dir is where the runtimes are kept, under <sdk>. An update replaces the window program's folder as a whole; what is
// here stays.
const Dir = "framegen"

// versionFile names the version of the runtime next to its files.
const versionFile = "version.txt"

// File is one file of a runtime, pinned by size and SHA-256. Packed > 0: it is taken out of a zip of Total bytes, where
// its deflated data are Packed bytes from Offset on.
type File struct {
	Name   string
	Size   int64
	SHA256 string
	URL    string

	Offset, Packed, Total int64
}

// Runtime is a vendor's signed files, downloaded from the vendor. The window program looks for them in Sub, under its
// own folder.
type Runtime struct {
	ID, Name, Version string
	License           string // where the vendor's terms are
	Licenses          []File // the terms themselves: agreed to before a download, and kept with the files
	Sub               string
	Files             []File
}

// DownloadBytes is what a download takes.
func (r Runtime) DownloadBytes() int64 {
	var n int64
	for _, f := range r.Files {
		if f.Packed > 0 {
			n += f.Packed
		} else {
			n += f.Size
		}
	}
	return n
}

const (
	fsrFiles   = "https://github.com/GPUOpen-LibrariesAndSDKs/FidelityFX-SDK/raw/v2.4.0/Kits/FidelityFX/signedbin/"
	xessFiles  = "https://github.com/intel/xess/raw/v3.0.2/bin/"
	streamline = "https://github.com/NVIDIA-RTX/Streamline/releases/download/v2.14.16/streamline-sdk-v2.14.16.zip"
	// NVIDIA has only the whole SDK, and its terms do not let others hand out its files on their own.
	streamlineBytes = 276016170
	// the terms, by the tag the files are taken from
	fsrLicense        = "https://github.com/GPUOpen-LibrariesAndSDKs/FidelityFX-SDK/raw/v2.4.0/Kits/FidelityFX/docs/license.md"
	xessLicense       = "https://github.com/intel/xess/raw/v3.0.2/LICENSE.txt"
	streamlineLicense = "https://github.com/NVIDIA-RTX/Streamline/raw/v2.14.16/license.txt"
)

var runtimes = []Runtime{
	{ID: FSR, Name: "AMD FSR", Version: "2.4.0", License: "https://github.com/GPUOpen-LibrariesAndSDKs/FidelityFX-SDK/tree/v2.4.0", Licenses: []File{
		{Name: "license.md", Size: 65770, SHA256: "32357259b965d6a8001e9e508ba60eda6034027c5923a7d226ffbaff813c2bfb", URL: fsrLicense},
	}, Files: []File{
		{Name: "amd_fidelityfx_loader_dx12.dll", Size: 39184, SHA256: "e2191d3c0828be45eb8affd4e3ec0378f2293adc345b772a7170edcf3b021ecb", URL: fsrFiles + "amd_fidelityfx_loader_dx12.dll"},
		{Name: "amd_fidelityfx_framegeneration_dx12.dll", Size: 29679376, SHA256: "e6843252f58b0341a0d80f6a20bc0d840643ee95bc48c22cac08745344577bb6", URL: fsrFiles + "amd_fidelityfx_framegeneration_dx12.dll"},
	}},
	{ID: XeSS, Name: "Intel XeSS", Version: "3.0.2", License: "https://github.com/intel/xess/blob/v3.0.2/LICENSE.txt", Licenses: []File{
		{Name: "LICENSE.txt", Size: 4194, SHA256: "784be42c39a4a4d03cf85d88e15e59d75828fca773ce45b8dbfffbd7eaf208df", URL: xessLicense},
	}, Files: []File{
		{Name: "libxell.dll", Size: 415368, SHA256: "d2030dcd694fda8f2ec7e044b13e6db8f0b56d4ba9113a5efad334e3f3ded8c7", URL: xessFiles + "libxell.dll"},
		{Name: "libxess_fg.dll", Size: 22957432, SHA256: "ec5e0c65e075570c6ede72618bb666d0be0c2e10b2ea9762c0fe8cb8e375ab27", URL: xessFiles + "libxess_fg.dll"},
	}},
	{ID: DLSS, Name: "NVIDIA DLSS", Version: "2.14.16", License: "https://github.com/NVIDIA-RTX/Streamline/tree/v2.14.16", Sub: "dlss", Licenses: []File{
		zipped("nvngx_dlss.license.txt", 26727, "3027f23ca5a46dd9cb8183fbd522983a86f64d7daac5982912bf9f214671f294", 33402420, 9256),
		zipped("reflex.license.txt", 20504, "ebf83c07fb3b2939908c3795d887afde3161c89a28ba391724efc784ce1bdabe", 58717112, 7617),
		{Name: "streamline.license.txt", Size: 1591, SHA256: "7b6f23e7d6f3ad6292f9308d2b42cdc3d82ae4e9b2abb55f230279d83bedd43d", URL: streamlineLicense},
	}, Files: []File{
		zipped("NvLowLatencyVk.dll", 57840, "2a77dc3e1c724b7eea5755be0ae7423752e79a2459fae72181a9f00e3507e5d6", 693023, 28693),
		zipped("nvngx_dlss.dll", 58956912, "d00b5b0ab29c3ca101b70c3a5ecb3a01b7ef33766a3383a28a18623083e6123e", 2278997, 31123363),
		zipped("nvngx_dlssg.dll", 7506544, "8d59d49b36410dd6b62fef2503a5871d347415bd85d943fa0848563a95dd50c7", 54977042, 3740014),
		zipped("sl.common.dll", 843904, "38eea3b4209afc455636ea372b5933d65fcc13becec6c84d101dcfc4d8648f75", 58724780, 390611),
		zipped("sl.dlss_g.dll", 637056, "3ed9538df724993bea8a050195a6a78b9c8c8a566d5b05ade477aab3c390e90f", 59659917, 291415),
		zipped("sl.dlss.dll", 422016, "18871eea87c90345da97d8109faa81ea7d5840e8d99b51b55b0e46cfa177f84e", 59951381, 194963),
		zipped("sl.interposer.dll", 652928, "b1d7395aebd7b9722841d64dcf7433680020b6a8e421f851c16d5ba0c2182edf", 60146399, 284521),
		zipped("sl.pcl.dll", 360064, "5698c38e722318681f215c9fe68e45b9bedd51378acc699d8eee26e961e57770", 61120315, 167273),
		zipped("sl.reflex.dll", 388736, "443577e869352436ff7ec8f4d9c90418d3e95368436ce219261e0f4f07a38122", 61287639, 180986),
	}},
}

func zipped(name string, size int64, sha256 string, offset, packed int64) File {
	return File{Name: name, Size: size, SHA256: sha256, URL: streamline, Offset: offset, Packed: packed, Total: streamlineBytes}
}

// Runtimes lists the three vendors' runtimes, in the order they are shown.
func Runtimes() []Runtime { return runtimes }

// RuntimeOf is the runtime with this ID.
func RuntimeOf(id string) (Runtime, bool) {
	for _, r := range runtimes {
		if r.ID == id {
			return r, true
		}
	}
	return Runtime{}, false
}

// Path is where r is kept under sdk.
func (r Runtime) Path(sdk string) string { return filepath.Join(sdk, Dir, r.ID) }

// Ready is whether every file of this version is in dir. The hashes were checked when they were put there.
func (r Runtime) Ready(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, versionFile))
	if err != nil || strings.TrimSpace(string(b)) != r.Version {
		return false
	}
	for _, f := range r.Files {
		if st, err := os.Stat(filepath.Join(dir, f.Name)); err != nil || !st.Mode().IsRegular() || st.Size() != f.Size {
			return false
		}
	}
	return true
}

// WantsDepth is whether a boot should give the window the game's depth: only DLSS uses it, and only when it is here.
func WantsDepth(meta *jsonord.Obj, sdk string) bool {
	r, ok := RuntimeOf(FromMeta(meta).Backend)
	return ok && r.ID == DLSS && r.Ready(r.Path(sdk))
}

// WriteVersion marks dir as complete: the last thing before it is moved into place.
func (r Runtime) WriteVersion(dir string) error {
	return os.WriteFile(filepath.Join(dir, versionFile), []byte(r.Version+"\n"), 0o644)
}

// ErrInUse: a window has the runtime open.
var ErrInUse = errors.New("frame generation runtime in use")

// Remove deletes runtime id, also where Place has put it. While a window uses it nothing is touched.
func Remove(sdk, windowDir, id string) error {
	r, ok := RuntimeOf(id)
	if !ok {
		return fmt.Errorf("unknown runtime %q", id)
	}
	placed := make([]string, len(r.Files))
	for i, f := range r.Files {
		placed[i] = filepath.Join(windowDir, r.Sub, f.Name)
		// Windows refuses to open the file of a loaded library for writing, under each of its names.
		fh, err := os.OpenFile(placed[i], os.O_RDWR, 0)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInUse, err)
		}
		fh.Close()
	}
	for _, path := range placed {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return os.RemoveAll(r.Path(sdk))
}

// ErrMissing: the runtime has not been downloaded, or not completely.
var ErrMissing = errors.New("frame generation runtime not installed")

// Place puts runtime id where the window program in windowDir looks for it: hard links, which take no space, or copies
// where the drive has none.
func Place(sdk, windowDir, id string) error {
	r, ok := RuntimeOf(id)
	if !ok {
		return fmt.Errorf("unknown runtime %q", id)
	}
	from := r.Path(sdk)
	if !r.Ready(from) {
		return ErrMissing
	}
	to := filepath.Join(windowDir, r.Sub)
	if err := os.MkdirAll(to, 0o755); err != nil {
		return err
	}
	for _, f := range r.Files {
		if err := place(filepath.Join(from, f.Name), filepath.Join(to, f.Name)); err != nil {
			return err
		}
	}
	return nil
}

func place(from, to string) error {
	want, err := os.Stat(from)
	if err != nil {
		return err
	}
	if have, err := os.Stat(to); err == nil {
		if os.SameFile(want, have) || have.Size() == want.Size() && have.ModTime().Equal(want.ModTime()) {
			return nil
		}
		if err := os.Remove(to); err != nil {
			return err // another window has the previous version open
		}
	}
	if os.Link(from, to) == nil {
		return nil
	}
	return copyFile(from, to, want)
}

func copyFile(from, to string, info os.FileInfo) (err error) {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := to + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(tmp)
		}
	}()
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	if err = os.Chtimes(tmp, info.ModTime(), info.ModTime()); err != nil {
		return err
	}
	return os.Rename(tmp, to)
}
