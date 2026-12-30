package ui

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"modavd/internal/appicons"
	"modavd/internal/emu"
	"modavd/internal/errs"
)

// The apps of an instance with their icons, for the cards and the 应用 page. They are read from the running guest in
// the background and kept under <root>\app-icons (package appicons); a request is always answered from what is kept,
// so an instance that is off shows its last list. A reading that fails changes nothing and fails nothing: it is logged.

const (
	appsWait  = 15 * time.Second
	appsRetry = 30 * time.Second // how soon a request may try again after a reading that failed
	appsAgain = 3 * time.Second  // how soon one that asks for a fresh list may
)

// appReads keeps one reading per instance at a time.
type appReads struct {
	mu sync.Mutex
	by map[int]*appRead
	wg sync.WaitGroup // the readings under way (tests)
}

type appRead struct {
	running, again bool
	// waited: a request was answered "reading", so the page is told when the reading ends, with news or without
	waited bool
	// ok is when the last reading that worked was asked, failed when the last one that did not ended.
	ok, failed time.Time
}

// of is instance i's record (the caller holds mu).
func (p *appReads) of(i int) *appRead {
	if p.by == nil {
		p.by = map[int]*appRead{}
	}
	a := p.by[i]
	if a == nil {
		a = &appRead{}
		p.by[i] = a
	}
	return a
}

// refreshApps reads instance i's apps in the background: after a start, an install or an import. A call while a
// reading is under way makes it read once more, since that one may have listed the apps before the change.
func (s *server) refreshApps(i int) {
	s.apps.mu.Lock()
	defer s.apps.mu.Unlock()
	a := s.apps.of(i)
	if a.running {
		a.again = true
		return
	}
	s.startReading(i, a)
}

// ensureApps reads the apps of a running instance unless this boot's were read already, for a boot the manager did
// not do (the command line, AUTO-MAS) or did before it was restarted. fresh reads them again: Android says nothing when
// an app comes or goes inside it (a store, a game's own installer, modavd install).
func (s *server) ensureApps(in emu.InstanceInfo, fresh bool) {
	booted := time.UnixMilli(in.StartedAtMS)
	s.apps.mu.Lock()
	defer s.apps.mu.Unlock()
	a := s.apps.of(in.Index)
	enough := a.ok.After(booted) || (a.failed.After(booted) && time.Since(a.failed) < appsRetry)
	if fresh {
		enough = time.Since(a.ok) < appsAgain || time.Since(a.failed) < appsAgain
	}
	if a.running || enough {
		return
	}
	s.startReading(in.Index, a)
}

// startReading runs the readings of instance i (the caller holds apps.mu).
func (s *server) startReading(i int, a *appRead) {
	a.running = true
	s.apps.wg.Add(1)
	go func() {
		defer s.apps.wg.Done()
		for {
			asked := time.Now()
			changed, err := s.readApps(i, asked)
			if err != nil && !errors.Is(err, appicons.ErrGone) && s.ctx.Err() == nil {
				s.log.Infof("实例 %d 读应用和图标失败: %v", i, err)
			}
			s.apps.mu.Lock()
			if err == nil {
				a.ok = asked
			} else {
				a.failed = time.Now()
			}
			a.running = a.again && s.ctx.Err() == nil
			a.again = false
			again := a.running
			tell := !again && a.waited && !changed // a change was told by readApps
			if !again {
				a.waited = false
			}
			s.apps.mu.Unlock()
			if !again {
				if tell {
					s.appsEvent(i)
				}
				return
			}
		}
	}()
}

// readApps asks instance i's guest, stores the answer and tells the page when the apps changed. The poller's backend
// is used: its messages go to the log file only, never into a job or the page.
func (s *server) readApps(i int, asked time.Time) (changed bool, err error) {
	owner, ok := appicons.Owner(s.root, i)
	if !ok {
		return false, appicons.ErrGone
	}
	ctx, cancel := context.WithTimeout(s.ctx, appsWait)
	defer cancel()
	res, err := s.poll.Shell(ctx, i, appicons.Command(), appsWait)
	if err != nil {
		return false, err
	}
	apps, whole := appicons.Parse(res.Output)
	if res.ExitCode != 0 || !whole {
		// What the guest said, unless it got as far as listing: the list itself does not belong in the log.
		said := ""
		if !strings.Contains(res.Output, "modavd-app") {
			said = clip(strings.TrimSpace(res.Output), 300)
		}
		return false, errs.Newf(errs.Internal, "客体没有给出完整的应用列表（退出码 %d）%s", res.ExitCode, said)
	}
	changed, err = appicons.Save(s.root, i, owner, apps, asked)
	if err != nil {
		return false, err
	}
	if changed {
		s.appsEvent(i)
	}
	return changed, nil
}

// appsChanged is the apps event.
type appsChanged struct {
	Index int `json:"index"`
}

// appsEvent tells the pages to ask for instance i's apps again.
func (s *server) appsEvent(i int) {
	s.hub.broadcast("apps", appsChanged{i})
}

// readingApps: a reading of instance i is under way. The caller is told when it ends.
func (s *server) readingApps(i int) bool {
	s.apps.mu.Lock()
	defer s.apps.mu.Unlock()
	a := s.apps.of(i)
	a.waited = a.waited || a.running
	return a.running
}

// ---- endpoints ---------------------------------------------------------------------------------------------------

type appView struct {
	Package string `json:"package"`
	Name    string `json:"name"` // the package name when the app has no other
	System  bool   `json:"system"`
	Icon    string `json:"icon,omitempty"`
}

// appList is GET /api/instances/{i}/apps.
type appList struct {
	Apps    []appView `json:"apps"`
	At      string    `json:"at"`
	Reading bool      `json:"reading"`
}

// handleApps is GET /api/instances/{i}/apps[?fresh=1]: the stored list, at once; what a reading finds comes as an event.
func (s *server) handleApps(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	in, ok := s.hub.cachedInstance(i, statusMaxAge)
	if !ok {
		info, err := s.mgr.Info(r.Context(), i)
		if err != nil {
			writeError(w, err)
			return
		}
		in = *info
	}
	if in.Status == emu.StatusOnline && in.Busy == "" && !in.AdbUnavailable {
		s.ensureApps(in, r.URL.Query().Get("fresh") == "1")
	}
	// before the list is loaded: "not reading" then means that it has what every earlier reading found
	reading := s.readingApps(i)
	list := appicons.Load(s.root, i)
	apps := make([]appView, 0, len(list.Apps))
	for _, a := range list.Apps {
		v := appView{Package: a.Package, Name: a.Name, System: a.System, Icon: a.Icon}
		if v.Name == "" {
			v.Name = a.Package
		}
		apps = append(apps, v)
	}
	writeJSON(w, http.StatusOK, appList{apps, list.At, reading})
}

// handleAppIcon is GET /api/app-icons/{hash}. The address names the content, so the page may keep it for good.
func (s *server) handleAppIcon(w http.ResponseWriter, r *http.Request) {
	data, err := appicons.Image(s.root, r.PathValue("hash"))
	if err != nil {
		writeError(w, errs.New(errs.NotFound, "没有这个应用图标"))
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	h.Set("X-Content-Type-Options", "nosniff")
	w.Write(data)
}

// handleLaunch is POST /api/instances/{i}/launch {"app": "<package>[/<activity>]"}: it opens the app on an instance that
// runs, the way `modavd launch` does, and answers when the app is in front or could not be opened (app.ok). A start with
// "launch" would do that too, but it runs the settings after a boot once more, and it adds a window to an instance that
// runs without one or refuses it.
func (s *server) handleLaunch(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	var body struct {
		App string `json:"app"`
	}
	if !decode(w, r, &body) {
		return
	}
	target, err := emu.ParseAppTarget(body.App)
	if err == nil {
		err = s.instanceBusy(i)
	}
	if err != nil {
		writeError(w, err)
		return
	}
	done, err := s.beginInstanceAction(kindLaunch, i)
	if err != nil {
		writeError(w, err)
		return
	}
	defer done()
	res, err := s.mgr.LaunchApp(r.Context(), i, target)
	if err != nil {
		writeError(w, err)
		return
	}
	if res.App != nil && res.App.Code == errs.AppNotInstalled {
		s.refreshApps(i) // the list still has it
	}
	writeJSON(w, http.StatusOK, res)
}
