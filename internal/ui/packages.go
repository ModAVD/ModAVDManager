package ui

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"modavd/internal/appproxy"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/report"
)

// The proxy and game pickers share the same guest query and last complete
// snapshot. Keep the original metadata key for existing installations.
const (
	packagesWait     = 15 * time.Second
	packagesSaveWait = 3 * time.Second
	// gmsPackage is the one system app the dialog offers: Google sign-in in a game goes through it.
	gmsPackage = "com.google.android.gms"
	gmsName    = "Google Play 服务"
)

// appPackage is one app the dialog offers for the list.
type appPackage struct {
	Package string `json:"package"`
	Name    string `json:"name"` // a game's Chinese name (report.GameName), 「Google Play 服务」; "" for the others
	UID     int    `json:"uid"`
	System  bool   `json:"system"` // Google Play 服务, the one system app offered
}

// packagesCmd lists the third-party apps, then (after the marker) Google Play 服务 when it is there; `pm list
// packages` matches names by substring, so the second part is filtered to the exact name.
const packagesCmd = "pm list packages -3 -U; echo " + systemMarker + "; pm list packages -s -U " + gmsPackage

const systemMarker = "--modavd-system--"

func notRunning(i int) error {
	// 409 per API.md, as for the screenshot
	return errs.Newf(errs.Busy, "实例 %d 没有开机", i).WithAdvice("开机后才能列出装了哪些应用；没开机时可以手填包名")
}

func packageListValue(pkgs []appPackage) *jsonord.Value {
	items := make([]*jsonord.Value, 0, len(pkgs))
	for _, p := range pkgs {
		o := jsonord.NewObject()
		o.Obj().Set("package", jsonord.NewString(p.Package))
		o.Obj().Set("name", jsonord.NewString(p.Name))
		o.Obj().Set("uid", jsonord.NewInt(int64(p.UID)))
		o.Obj().Set("system", jsonord.NewBool(p.System))
		items = append(items, o)
	}
	return jsonord.NewArray(items...)
}

// savedPackages reads the last complete guest package list. A present empty array is a valid observation of a
// guest with no matching packages, so the bool distinguishes it from an instance that has never been observed.
func (s *server) savedPackages(i int) ([]appPackage, bool) {
	items := s.root.InstanceMeta(i).Get(appproxy.PackagesMetaKey).Items()
	if items == nil {
		return nil, false
	}
	pkgs := make([]appPackage, 0, len(items))
	for _, item := range items {
		o := item.Obj()
		if o == nil {
			return nil, false
		}
		name, nameOK := o.Get("package").Str()
		uid, uidOK := o.Get("uid").Int()
		system, systemOK := o.Get("system").BoolVal()
		if !nameOK || !uidOK || !systemOK || !appproxy.ValidPackage(name) || uid < 0 || uid > int64(^uint32(0)) {
			return nil, false
		}
		display, _ := o.Get("name").Str()
		pkgs = append(pkgs, appPackage{Package: name, Name: display, UID: int(uid), System: system})
	}
	return pkgs, true
}

// errInstanceGone: instances.<i> is not in mas-avd.json (deleted meanwhile); EditInstanceMetaContext hands fn an empty
// object then, and writing the snapshot into it would bring the deleted instance's entry back.
var errInstanceGone = errors.New("instance metadata is gone")

func (s *server) persistPackages(ctx context.Context, i int, pkgs []appPackage) error {
	return s.root.EditInstanceMetaContext(ctx, i, func(meta *jsonord.Obj) error {
		if meta.Len() == 0 {
			return errInstanceGone
		}
		meta.Set(appproxy.PackagesMetaKey, packageListValue(pkgs))
		return nil
	})
}

// savePackages is deliberately best effort. It is called beside lifecycle work, and a guest or metadata
// failure must never turn a successful boot, shutdown or dialog request into an error.
func (s *server) savePackages(ctx context.Context, b backend, i int, timeout time.Duration) {
	res, err := b.Shell(ctx, i, packagesCmd, timeout)
	if err != nil {
		s.log.Debugf("实例 %d 记应用名单时读不到客体: %v", i, err)
		return
	}
	pkgs, ok := parsePackages(res.Output)
	if !ok {
		s.log.Debugf("实例 %d 记应用名单时客体输出不完整", i)
		return
	}
	writeCtx, cancel := context.WithTimeout(ctx, packagesSaveWait)
	defer cancel()
	if err := s.persistPackages(writeCtx, i, pkgs); err != nil && !errors.Is(err, errInstanceGone) {
		s.log.Debugf("实例 %d 记应用名单失败: %v", i, err)
	}
}

func (s *server) savePackagesAsync(b backend, i int, timeout time.Duration) {
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, timeout)
		defer cancel()
		s.savePackages(ctx, b, i, timeout)
	}()
}

func (s *server) persistPackagesAsync(i int, pkgs []appPackage) {
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, packagesSaveWait)
		defer cancel()
		if err := s.persistPackages(ctx, i, pkgs); err != nil && !errors.Is(err, errInstanceGone) {
			s.log.Debugf("实例 %d 记应用名单失败: %v", i, err)
		}
	}()
}

type packageList struct {
	Packages []appPackage `json:"packages"`
	Cached   bool         `json:"cached,omitempty"`
}

func (s *server) writeSavedPackages(w http.ResponseWriter, i int) {
	if pkgs, found := s.savedPackages(i); found {
		writeJSON(w, http.StatusOK, packageList{Packages: pkgs, Cached: true})
		return
	}
	writeError(w, notRunning(i))
}

// handlePackages serves GET /api/instances/{i}/packages. The caller can
// distinguish a snapshot from an online list even when its card is stale.
func (s *server) handlePackages(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	if in, ok := s.hub.cachedInstance(i, statusMaxAge); ok && !in.Booted {
		s.writeSavedPackages(w, i)
		return
	}
	res, err := s.mgr.Shell(r.Context(), i, packagesCmd, packagesWait)
	if err != nil {
		if errs.CodeOf(err) == errs.Unsupported { // emu: not running
			s.writeSavedPackages(w, i)
			return
		}
		writeError(w, err)
		return
	}
	pkgs, ok := parsePackages(res.Output)
	if !ok {
		writeError(w, errs.Newf(errs.Internal, "列不出实例 %d 装的应用：%s", i, orText(clip(strings.TrimSpace(res.Output), 300), "没有输出")))
		return
	}
	s.persistPackagesAsync(i, pkgs)
	writeJSON(w, http.StatusOK, packageList{Packages: pkgs})
}

// parsePackages reads packagesCmd's output ("package:<name> uid:<uid>" lines). false when the shell did not get to the
// marker, or pm said something other than packages for the third-party part (it fails while Android is not up); a
// guest with no third-party app at all says nothing there. Games gameNames knows come first, then by name; the system
// app last.
func parsePackages(out string) ([]appPackage, bool) {
	pkgs := []appPackage{}
	system, marker, other := false, false, false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == systemMarker {
			system, marker = true, true
			continue
		}
		rest, found := strings.CutPrefix(line, "package:")
		if !found {
			other = other || (line != "" && !system)
			continue
		}
		name, uid, _ := strings.Cut(rest, " uid:")
		name = strings.TrimSpace(name)
		if !appproxy.ValidPackage(name) || (system && name != gmsPackage) {
			continue
		}
		// "uid:10123", or "uid:10123,1010123" with more users
		uid = strings.TrimSpace(uid)
		if k := strings.IndexFunc(uid, func(r rune) bool { return r < '0' || r > '9' }); k >= 0 {
			uid = uid[:k]
		}
		p := appPackage{Package: name, System: system}
		p.UID, _ = strconv.Atoi(uid)
		p.Name, _ = report.GameName(name)
		if system {
			p.Name = gmsName
		}
		pkgs = append(pkgs, p)
	}
	if !marker || (other && !slices.ContainsFunc(pkgs, func(p appPackage) bool { return !p.System })) {
		return nil, false
	}
	slices.SortStableFunc(pkgs, func(a, b appPackage) int {
		rank := func(p appPackage) int {
			switch {
			case p.System:
				return 2
			case p.Name != "":
				return 0
			}
			return 1
		}
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(a.Package, b.Package)
	})
	return pkgs, true
}
