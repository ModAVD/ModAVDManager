package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/i18n"
	"modavd/internal/logx"
)

const (
	// maxUpload: game packages are 1-3 GB; anything far beyond that is a wrong file, and it would fill %TEMP%.
	maxUpload = 8 << 30
	// uploadSpare: what has to stay free on the drive besides the package itself.
	uploadSpare = 256 << 20
	// uploadMaxAge: upload folders older than this are leftovers of a manager that did not get to delete them.
	uploadMaxAge = 24 * time.Hour
)

// uploadRoot is %TEMP%\modavd-ui, for the small files that are imported.
func uploadRoot() string { return filepath.Join(os.TempDir(), "modavd-ui") }

// apkRoot is where an uploaded APK waits for its installation: next to the other large downloads of this root. The
// system drive, where %TEMP% usually is, need not have room for a copy of a game (ModAVD/ModAVD#899).
func (s *server) apkRoot() string { return filepath.Join(s.root.Dir, "downloads") }

// uploadDiskFree is replaced by tests.
var uploadDiskFree = emu.DiskFree

// handleInstallPick is POST /api/instances/{i}/install/pick: the user chooses the APK in a dialog of Windows, and it is
// installed from where it is, without a copy. The page only asks for the dialog; it cannot name a path. The answer is
// the job, or {} when nothing was chosen.
func (s *server) handleInstallPick(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok || !decode(w, r, &struct{}{}) {
		return
	}
	if err := s.checkFree(kindInstall, i); err != nil {
		writeError(w, err)
		return
	}
	path, err := s.pickAPK()
	if err != nil {
		writeError(w, err)
		return
	}
	if path == "" || r.Context().Err() != nil {
		writeJSON(w, http.StatusOK, struct{}{})
		return
	}
	name := filepath.Base(path)
	if err := checkAPKName(name); err != nil {
		writeError(w, err)
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		writeError(w, errs.Wrap(errs.InvalidArgument, err, "无法读取所选安装包").WithOutput(err.Error()))
		return
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		writeError(w, errs.Newf(errs.InvalidArgument, "%s 是空文件或不是普通文件", name))
		return
	}
	s.startInstall(w, i, path, "", func() {})
}

func (s *server) pickAPK() (string, error) {
	if !s.folders.picker.TryLock() {
		return "", errs.New(errs.Busy, "已经打开了一个选择窗口，请先完成选择")
	}
	defer s.folders.picker.Unlock()
	pick := s.folders.apk
	if pick == nil {
		pick = pickAPKFile
	}
	return pick(i18n.T("选择要安装的 APK 文件"))
}

func checkAPKName(name string) error {
	if !strings.EqualFold(filepath.Ext(name), ".apk") {
		return errs.Newf(errs.InvalidArgument, "%s 不是 .apk 安装包（.xapk、拆分安装包暂不支持）", name)
	}
	return nil
}

// startInstall begins the job that installs path and answers the request. done runs when path is no longer needed.
func (s *server) startInstall(w http.ResponseWriter, i int, path, pkg string, done func()) {
	name := filepath.Base(path)
	v, err := s.startJobFor(kindInstall, i, name, func(ctx context.Context, j *job, b backend) (any, error) {
		defer done()
		s.setProgress(j, jobProgress{Step: "install", Message: fmt.Sprintf("实例 %d 正在安装 %s", i, name), Total: progressTotal})
		var res *emu.InstallResult
		var err error
		if pkg != "" {
			res, err = b.InstallNewAPK(ctx, i, path, pkg)
		} else {
			res, err = b.InstallAPK(ctx, i, path)
		}
		if err != nil {
			return nil, err
		}
		// the page shows the file the user picked, not where it is
		res.APK = name
		s.refreshApps(i)
		s.setProgress(j, jobProgress{Step: "done", Message: fmt.Sprintf("实例 %d 已安装 %s", i, name), Done: progressTotal, Total: progressTotal})
		return res, nil
	})
	if err != nil {
		done()
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, v)
}

// refuseUpload answers an upload that goes no further. What the page is still sending is read first: with the answer
// before that, the connection breaks under the page and it only learns that the server is unreachable.
func refuseUpload(w http.ResponseWriter, r *http.Request, err error) {
	_, _ = io.Copy(io.Discard, r.Body)
	writeError(w, err)
}

type countedBody struct {
	io.ReadCloser
	n int64
}

func (c *countedBody) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	c.n += int64(n)
	return n, err
}

// handleInstall is POST /api/instances/{i}/install: the multipart field "apk" is streamed to a file under apkRoot
// (never held in memory), installed by a job, and deleted when the job ends.
func (s *server) handleInstall(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	// A separate route is essential. An older server could ignore a new
	// query or multipart field and perform a replacement install instead.
	pkg := r.PathValue("package")
	if pkg != "" {
		if err := emu.ValidateAppPackage(pkg); err != nil {
			refuseUpload(w, r, err)
			return
		}
	}
	if err := s.checkFree(kindInstall, i); err != nil {
		refuseUpload(w, r, err)
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "multipart/form-data" {
		writeError(w, errs.New(errs.Usage, "安装 APK 要用 multipart/form-data 上传，文件字段名 apk"))
		return
	}
	body := &countedBody{ReadCloser: r.Body}
	r.Body = body
	s.log.Infof("实例 %d 开始接收安装包，共 %.1f MB", i, float64(max(r.ContentLength, 0))/(1<<20))
	dir, path, err := receiveAPK(r, s.apkRoot())
	if err != nil {
		got := float64(body.n) / (1 << 20)
		if r.Context().Err() != nil {
			s.log.Infof("实例 %d 的安装包没有传完，页面已取消或断开，收到 %.1f MB", i, got)
		} else {
			s.log.Warnf("实例 %d 未能收完安装包，已收到 %.1f MB", i, got)
			s.log.Infof("%s", errs.LogText(err))
		}
		refuseUpload(w, r, err)
		return
	}
	s.startInstall(w, i, path, pkg, func() { os.RemoveAll(dir) })
}

// receiveAPK streams the "apk" part into a new folder under parent and returns the folder and the file.
func receiveAPK(r *http.Request, parent string) (dir, path string, err error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return "", "", errs.Wrap(errs.Usage, err, "上传的内容不是有效的 multipart/form-data")
	}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return "", "", errs.New(errs.Usage, "上传里没有文件字段 apk")
		}
		if err != nil {
			return "", "", uploadError(err)
		}
		if part.FormName() != "apk" {
			part.Close()
			continue
		}
		name := safeFileName(part.FileName())
		if err := checkAPKName(name); err != nil {
			part.Close()
			return "", "", err
		}
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return "", "", errs.Wrap(errs.Internal, err, "无法创建接收文件所需的临时文件夹").WithOutput(err.Error())
		}
		if err := checkUploadSpace(parent, r.ContentLength); err != nil {
			return "", "", err
		}
		dir, err := os.MkdirTemp(parent, "upload-")
		if err != nil {
			return "", "", errs.Wrap(errs.Internal, err, "无法创建接收文件所需的临时文件夹").WithOutput(err.Error())
		}
		path := filepath.Join(dir, name)
		n, err := saveTo(path, part)
		if err != nil {
			os.RemoveAll(dir)
			return "", "", err
		}
		if n == 0 {
			os.RemoveAll(dir)
			return "", "", errs.Newf(errs.InvalidArgument, "上传的 %s 是空文件", name)
		}
		return dir, path, nil
	}
}

// checkUploadSpace: size is that of the whole request, the package and a few lines around it; -1 when it is not known.
// A drive that does not tell how much is free is not in the way.
func checkUploadSpace(dir string, size int64) error {
	free, err := uploadDiskFree(dir)
	if err != nil || size <= 0 || free >= uint64(size)+uploadSpare {
		return nil
	}
	const gb = 1 << 30
	return errs.Newf(errs.PrecheckFailed, "磁盘空间不足：上传安装包需要 %.1f GB，临时文件夹所在磁盘只剩 %.1f GB",
		float64(uint64(size)+uploadSpare)/gb, float64(free)/gb).WithOutput(dir).WithAdvice("清理磁盘后重试")
}

func saveTo(path string, src io.Reader) (int64, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return 0, errs.Wrap(errs.Internal, err, "无法保存上传的临时文件").WithOutput(err.Error())
	}
	n, err := io.Copy(f, src)
	if cerr := f.Close(); err == nil && cerr != nil {
		return n, errs.Wrap(errs.Internal, cerr, "无法保存上传的临时文件").WithOutput(cerr.Error())
	}
	if err != nil {
		return n, uploadError(err)
	}
	return n, nil
}

func uploadError(err error) error {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return errs.Newf(errs.InvalidArgument, "安装包超过 %d GB 的上传限制", maxUpload>>30)
	}
	if diskFull(err) {
		return errs.Wrap(errs.PrecheckFailed, err, "磁盘空间不足，安装包未传完").WithOutput(err.Error()).WithAdvice("清理磁盘后重试")
	}
	return errs.Wrap(errs.Usage, err, "文件未上传完整").WithOutput(err.Error())
}

// safeFileName keeps the user's file name (InstallAPK and the logs show it) minus what Windows cannot store.
func safeFileName(name string) string {
	// the last path element by hand: filepath.Base would also take "a:" of "a:b.apk" for a drive
	name = name[strings.LastIndexAny(name, `\/`)+1:]
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimRight(strings.TrimSpace(name), ". ")
	if name == "" || name == "." {
		return "upload.apk"
	}
	return name
}

// cleanUploads removes upload folders a previous manager left behind (crash, power cut).
func cleanUploads(log *logx.Logger, dirs ...string) {
	for _, dir := range dirs {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if !e.IsDir() || !strings.HasPrefix(e.Name(), "upload-") {
				continue
			}
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > uploadMaxAge {
				if os.RemoveAll(filepath.Join(dir, e.Name())) == nil {
					log.Debugf("删除了遗留的上传文件夹 %s", e.Name())
				}
			}
		}
	}
}
