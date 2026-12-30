package ui

// The update part of the manager's settings (API.md "更新"): the root's ModAVD package version and update state, the
// update source (GitHub / MirrorChyan) and the MirrorChyan CDK, a check on request, and 更新 (update_apply.go). The
// source and credentials are also used by `modavd update`. Opening the settings page checks once.

import (
	"context"
	"net/http"
	"sync"
	"time"

	"modavd/internal/errs"
	"modavd/internal/root"
	"modavd/internal/update"
)

const updateCheckTimeout = time.Minute

// updateView is GET /api/update and the "update" event.
type updateView struct {
	*update.Status
	GitHubMirrorMode string     `json:"github_mirror_mode"`
	ProxySet         bool       `json:"proxy_set"`
	Checking         bool       `json:"checking"`
	CheckedAt        string     `json:"checked_at"`      // RFC 3339, "" when not checked since the manager started
	Error            *errorBody `json:"error"`           // the last check's failure
	InstallByCLI     bool       `json:"install_by_cli"`  // 更新 is not offered here (CanInstall false): only the CLI installs
	CanInstall       bool       `json:"can_install"`     // POST /api/update/apply may be tried
	PreparedUpdate   bool       `json:"prepared_update"` // a staged upgrade or a same-version repair
	// Handoff is what the CLI reported after the last 更新 handed to it (the swap and the manager's restart); null when
	// no matching hand-off was delivered, or a window has already claimed the notification.
	Handoff           *update.HandoffResult `json:"handoff"`
	LastUpdateFailure *update.HandoffError  `json:"last_update_failure"`
	// The last four characters of the saved credentials: only the manager's own page gets them, not `modavd update --json`.
	CDKTail         string `json:"cdk_tail"`
	GitHubTokenTail string `json:"github_token_tail"`
}

type updatePanel struct {
	mu       sync.Mutex
	checking bool
	checked  *update.Status // the last successful check
	at       time.Time
	err      *errorBody
	handoff  *update.HandoffResult // matching result received at startup or from a later CLI restart
}

func (p *updatePanel) busy() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.checking
}

func (s *server) updater() *update.Updater { return update.New(s.root, s.log, update.Options{}) }

func (s *server) updateView() updateView { return s.updateViewAfterCheck(nil) }

func (s *server) updateViewAfterCheck(fresh *update.Status) updateView {
	u := s.updater()
	st := s.updateStatus(u)
	lastFailure := u.LastManagerFailure(st)
	p := s.upd
	p.mu.Lock()
	defer p.mu.Unlock()
	if c := p.checked; c != nil && c.Channel == st.Channel { // what another channel had says nothing about this one
		st.Checked, st.LatestVersion, st.LatestSource, st.LatestSize, st.RequiredAutoMAS, st.ReleaseURL =
			true, c.LatestVersion, c.LatestSource, c.LatestSize, c.RequiredAutoMAS, c.ReleaseURL
		st.RequiredUpdater, st.NextOnly, st.GitHubNewer = c.RequiredUpdater, c.NextOnly, c.GitHubNewer
		if latest, ok := update.ParseVersion(c.LatestVersion); ok {
			cur, known := update.ParseVersion(st.CurrentVersion)
			st.UpdateAvailable = known && cur.Less(latest) || !known && u.Offers(latest)
		}
		if st.UpdateAvailable {
			st.PackageID = c.PackageID
		}
		if c == fresh && st.Updatable && c.Updatable && st.CurrentVersion == c.CurrentVersion &&
			st.EngineDamaged == c.EngineDamaged && st.UpdateAvailable == c.UpdateAvailable {
			// This response and its event can use the scan from the check that
			// just completed. A later refresh must not reuse a negative Classic
			// result; an instance could have been registered in the meantime.
			st.UpdaterUpgradeRequired, st.Advice, st.Message = c.UpdaterUpgradeRequired, c.Advice, c.Message
		} else {
			u.RefreshUpdaterRequirement(st)
		}
	}
	can := s.canInstall()
	if st.LinuxPackage {
		can = s.packageInstallable(st)
	}
	v := updateView{Status: st, Checking: p.checking, Error: p.err, InstallByCLI: !can, CanInstall: can, PreparedUpdate: stagedNewer(u, st),
		Handoff: p.handoff, LastUpdateFailure: lastFailure}
	if repair := st.RepairMessage(v.PreparedUpdate); repair != "" {
		st.Message = repair
	}
	settings := update.LoadSettings()
	v.CDKTail, v.GitHubTokenTail = settings.Tails()
	v.ProxySet = settings.HasProxy()
	v.GitHubMirrorMode = settings.GitHubMirrorMode()
	if !p.at.IsZero() {
		v.CheckedAt = p.at.Format(time.RFC3339)
	}
	return v
}

// canInstall: 更新 may be tried here — the manager knows how to come back, and the package is one that the command line
// replaces for it (Windows). A Linux package has its own answer (packageInstallable).
func (s *server) canInstall() bool { return s.reopen != nil && root.CurrentPlatform().Windows() }

func (s *server) handleUpdateGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.updateView())
}

// The page claims a notification before showing it. Every window shares this claim, so opening another window
// or reconnecting an event stream cannot show the same result again.
func (s *server) handleUpdateHandoffTake(w http.ResponseWriter, r *http.Request) {
	id, ok := decodeHandoffID(w, r)
	if !ok {
		return
	}
	p := s.upd
	p.mu.Lock()
	var res *update.HandoffResult
	if p.handoff != nil && p.handoff.ID == id {
		if p.handoff.Fresh(time.Now()) {
			res = p.handoff
		}
		p.handoff = nil
	}
	p.mu.Unlock()
	s.hub.broadcast("update", s.updateView())
	writeJSON(w, http.StatusOK, res)
}

// A CLI restart can encounter an already running manager. That launch forwards only its own ID here, before
// opening the existing window. The ordinary launcher never asks this endpoint to read a file.
func (s *server) handleUpdateHandoffReceive(w http.ResponseWriter, r *http.Request) {
	id, ok := decodeHandoffID(w, r)
	if !ok {
		return
	}
	p := s.upd
	p.mu.Lock()
	res := update.TakeHandoff(s.root, id, time.Now())
	if res != nil {
		p.handoff = res
	}
	p.mu.Unlock()
	if res != nil {
		s.hub.broadcast("update", s.updateView())
	}
	writeJSON(w, http.StatusOK, struct {
		Received bool `json:"received"`
	}{res != nil})
}

func decodeHandoffID(w http.ResponseWriter, r *http.Request) (update.HandoffID, bool) {
	var body struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &body) {
		return "", false
	}
	id, err := update.ParseHandoffID(body.ID)
	if err != nil {
		writeError(w, err)
		return "", false
	}
	return id, true
}

func (s *server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if !decode(w, r, &struct{}{}) {
		return
	}
	p := s.upd
	p.mu.Lock()
	if p.checking {
		p.mu.Unlock()
		writeError(w, errs.New(errs.Busy, "正在检查，稍后再试"))
		return
	}
	p.checking = true
	p.mu.Unlock()
	s.hub.broadcast("update", s.updateView())

	ctx, cancel := context.WithTimeout(r.Context(), updateCheckTimeout)
	defer cancel()
	st, err := s.checkUpdate(ctx)
	p.mu.Lock()
	p.checking, p.at = false, time.Now()
	if err != nil {
		p.err = newErrorBody(err)
		s.log.Warnf("检查 ModAVD 更新没成功: %s", errs.As(err).Message)
	} else {
		p.err, p.checked = nil, st
	}
	p.mu.Unlock()
	v := s.updateViewAfterCheck(st)
	s.hub.broadcast("update", v)
	writeJSON(w, http.StatusOK, v)
}

// updateSettingsChange is the user's settings and the channel, which is the root's. They are saved in different files,
// so a request changes one or the other.
type updateSettingsChange struct {
	update.SettingsChange
	Channel *string `json:"channel"`
}

// handleUpdateSettings accepts only settings changes, with an empty credential clearing it.
func (s *server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var body updateSettingsChange
	if !decode(w, r, &body) {
		return
	}
	user := body.SettingsChange != (update.SettingsChange{})
	var err error
	switch {
	case user && body.Channel != nil:
		err = errs.New(errs.Usage, "更新通道要单独修改")
	case user:
		_, err = update.SaveCredentials(body.SettingsChange)
	case body.Channel != nil:
		err = update.SaveChannel(s.root, *body.Channel)
	default:
		err = errs.New(errs.Usage, "请提供要修改的更新设置")
	}
	if err != nil {
		writeError(w, err)
		return
	}
	v := s.updateView()
	s.hub.broadcast("update", v)
	writeJSON(w, http.StatusOK, v)
}
