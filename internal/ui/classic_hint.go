package ui

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// The manager owns this preference, not the browser profile or an instance root. Claim it before showing the
// prompt so two simultaneous classic starts, even from different managers, can't both show it.
const classicMigrationHintFile = "classic-migration-hint.seen"

func claimClassicMigrationHint(dir string) (bool, error) {
	if dir == "" {
		return false, os.ErrNotExist
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	f, err := os.OpenFile(filepath.Join(dir, classicMigrationHintFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// The empty flag exists now; a close error cannot make this claim available again.
	_ = f.Close()
	return true, nil
}

func (s *server) handleClassicMigrationHint(w http.ResponseWriter, r *http.Request) {
	// Only Windows can create a Next Android 17 instance.
	if !root.CurrentPlatform().Windows() {
		s.handleNoAPI(w, r)
		return
	}
	if !decode(w, r, &struct{}{}) {
		return
	}
	show, err := claimClassicMigrationHint(host.UserSettingsDir())
	if err != nil {
		writeError(w, errs.Wrap(errs.Internal, err, "保存迁移提示设置失败"))
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Show bool `json:"show"`
	}{Show: show})
}
