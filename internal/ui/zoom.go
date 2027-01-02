package ui

import (
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"

	"modavd/internal/emu"
	"modavd/internal/errs"
)

// The two buttons of an instance that is watched large (js/zoom.js) that need more than its picture and its input.

// handleRaiseWindow is POST /api/instances/{i}/window: the emulator window comes to the front. An instance running in
// the background gets one where its engine can (the new one, without a restart).
func (s *server) handleRaiseWindow(w http.ResponseWriter, r *http.Request) {
	s.windowAction(w, r, func(i int) error {
		res, err := s.mgr.RaiseWindow(detached(r), i)
		if err == nil && res.Windows == 0 {
			err = errs.Newf(errs.NotReady, "实例 %d 的窗口未能打开", i).WithAdvice("请稍后重试；如果仍然无法打开，请关机后重新开机")
		}
		return err
	})
}

// Hide keeps the existing display session so RaiseWindow can reveal it.
func (s *server) handleHideWindow(w http.ResponseWriter, r *http.Request) {
	s.windowAction(w, r, func(i int) error {
		_, err := s.mgr.SetWindowVisible(detached(r), i, false)
		return err
	})
}

// handleDetachWindow is DELETE /api/instances/{i}/window: the emulator window closes and the instance runs on in the
// background. One without a window is left as it is.
func (s *server) handleDetachWindow(w http.ResponseWriter, r *http.Request) {
	s.windowAction(w, r, func(i int) error {
		_, err := s.mgr.Detach(detached(r), i)
		return err
	})
}

// windowAction serializes display actions on a booted instance.
func (s *server) windowAction(w http.ResponseWriter, r *http.Request, run func(i int) error) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	if !decode(w, r, &struct{}{}) {
		return
	}
	release, err := s.beginInstanceAction(kindWindow, i)
	if err != nil {
		writeError(w, err)
		return
	}
	defer release()
	in, err := s.instanceNow(r.Context(), i)
	if err != nil {
		writeError(w, err)
		return
	}
	if !in.Booted {
		writeError(w, notBooted(i))
		return
	}
	if err := run(i); err != nil {
		writeError(w, err)
		return
	}
	s.hub.requestRefresh() // whether it has a window may have changed
	s.kickBossKeys()       // the tray snapshot must refresh even when no page is connected
	writeJSON(w, http.StatusOK, struct{}{})
}

// handleSaveScreenshot is POST /api/instances/{i}/screenshot: the picture as it is now, at its own size, becomes a new
// file in the user's Pictures folder. The page names neither the folder nor the file.
func (s *server) handleSaveScreenshot(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	if !decode(w, r, &struct{}{}) {
		return
	}
	dir, why := s.picturesDir()
	if dir == "" {
		writeError(w, noPictures(why))
		return
	}
	in, err := s.instanceNow(r.Context(), i)
	if err != nil {
		writeError(w, err)
		return
	}
	if !in.Booted {
		writeError(w, notBooted(i))
		return
	}
	data, _, err := s.screenshot(r.Context(), i, true, 0)
	if err != nil {
		writeError(w, err)
		return
	}
	name, err := emu.SavePicture(dir, shotName(in, time.Now()), data)
	if err != nil {
		writeError(w, errs.Wrap(errs.Internal, err, "无法保存截图").WithOutput(err.Error()).WithAdvice("请检查「图片」文件夹所在磁盘的剩余空间和写入权限"))
		return
	}
	writeJSON(w, http.StatusOK, struct {
		File string `json:"file"`
	}{name})
}

func noPictures(why string) error {
	return errs.New(errs.NotFound, "找不到「图片」文件夹").WithOutput(why)
}

// shownName is what the page calls the instance.
func shownName(in emu.InstanceInfo) string {
	if title := strings.TrimSpace(in.Title); title != "" && title != in.Name {
		return title
	}
	return fmt.Sprintf("emu-%d", in.Index)
}

// shotName is what the file of a screenshot is called, without the extension: the name of the instance as the page shows
// it and the time. A character no file name may have becomes "_".
func shotName(in emu.InstanceInfo, at time.Time) string {
	title := shownName(in)
	name := []rune(strings.TrimLeft(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, title), ". "))
	if len(name) > 60 {
		name = name[:60]
	}
	return strings.TrimSpace(string(name)) + at.Format(" 2006-01-02 15-04-05")
}
