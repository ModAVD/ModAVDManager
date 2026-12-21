package update

// The last release metadata a check saw, kept in .update\latest-release.json. A staged package is installed later,
// possibly by another process (the hand-off CLI) that asks no source. Its release note may have been edited since
// staging to ask for a newer updater, so the install checks min_updater again against what the last check saw. When
// nothing is known (no check since, a different version, a damaged file) the conclusion from staging stands: nothing
// here goes to the network.

import (
	"encoding/json"
	"path/filepath"

	"modavd/internal/root"
)

const latestNotesFile = "latest-release.json"

type latestNotes struct {
	Version    string `json:"version"`
	MinUpdater string `json:"min_updater"`
}

func (l layout) latestNotesPath() string { return filepath.Join(l.dir(), latestNotesFile) }

// saveLatestNotes records r for a later install. Best effort, and only where the updater already has its directory:
// a check must not create it.
func (u *Updater) saveLatestNotes(r *release) {
	if !isDir(u.l.dir()) {
		return
	}
	data, err := json.Marshal(latestNotes{Version: r.version.String(), MinUpdater: r.minUpdater})
	if err == nil {
		tmp := u.l.latestNotesPath() + ".tmp"
		if err = writeFileSync(tmp, data); err == nil {
			err = root.ReplaceWithRetry(tmp, u.l.latestNotesPath())
		}
	}
	if err != nil {
		u.Log.Warnf("记不下最新发布说明里的最低版本要求: %v", err)
	}
}

// savedMinUpdater is the min_updater the last check saw for exactly version v ("" when none or not known).
func (u *Updater) savedMinUpdater(v Version) string {
	data, err := root.ReadFileShared(u.l.latestNotesPath())
	if err != nil {
		return ""
	}
	var n latestNotes
	if json.Unmarshal(trimBOM(data), &n) != nil {
		return ""
	}
	if got, ok := ParseVersion(n.Version); !ok || got != v {
		return ""
	}
	return n.MinUpdater
}

// recheckMinUpdater runs the min_updater check again for the staged version before it is swapped in, with the
// release note this run fetched (st) or else the one the last check saw. Neither known: the staging check stands.
func (u *Updater) recheckMinUpdater(st *Status, staged Version) error {
	return u.minUpdaterCheck(&release{version: staged, minUpdater: u.matchingMinimum(st, staged)})
}

func (u *Updater) matchingMinimum(st *Status, staged Version) string {
	if latest, ok := ParseVersion(st.LatestVersion); st.Checked && ok && latest == staged {
		return st.RequiredUpdater
	}
	return u.savedMinUpdater(staged)
}
