package ui

import (
	"net/http"

	"modavd/internal/errs"
	"modavd/internal/theme"
)

// The manager's light / dark choice (ModAVD/ModAVD#386) is saved for the Windows user (internal/theme, theme.json), not
// in the page's own storage: every emulator the manager or the CLI starts gets it as MODAVD_THEME for its title bar.

type themeView struct {
	Preference string `json:"preference"` // "system", "light" or "dark"
	Saved      bool   `json:"saved"`      // false: nothing saved yet (the page moves its own old choice over once)
	Color      string `json:"color"`      // the interface colour, "" for the default one; only the page uses it
}

func currentTheme() themeView {
	p, ok := theme.Saved()
	return themeView{Preference: p, Saved: ok, Color: theme.Color()}
}

// handleTheme is GET /api/theme.
func (s *server) handleTheme(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, currentTheme())
}

// handleSetTheme is PUT /api/theme {"preference":"system"|"light"|"dark", "color":"…"}, one of them or both: saves the
// choice for this Windows user. Emulators started from now on get the theme; running ones keep theirs until they start
// again. The colour is the page's own.
func (s *server) handleSetTheme(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Preference *string `json:"preference"`
		Color      *string `json:"color"`
	}
	if !decode(w, r, &req) {
		return
	}
	switch {
	case req.Preference == nil && req.Color == nil:
		writeError(w, errs.New(errs.Usage, "缺少 preference 或 color"))
		return
	case req.Preference != nil && !theme.Valid(*req.Preference):
		writeError(w, errs.Newf(errs.InvalidArgument, "不认识的主题 %q", *req.Preference))
		return
	case req.Color != nil && !theme.ValidColor(*req.Color):
		writeError(w, errs.Newf(errs.InvalidArgument, "不认识的颜色 %q", *req.Color))
		return
	}
	var err error
	if req.Preference != nil {
		if err = theme.SavePreference(*req.Preference); err == nil {
			s.log.Infof("界面主题改为 %s", *req.Preference)
		}
	}
	if err == nil && req.Color != nil {
		err = theme.SaveColor(*req.Color)
	}
	if err != nil {
		writeError(w, errs.Wrap(errs.Internal, err, "无法保存管理器的外观设置").WithOutput(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, currentTheme())
}
