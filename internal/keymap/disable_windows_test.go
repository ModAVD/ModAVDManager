package keymap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

// Supply only the OS queries. Save still has to verify the instance, its
// window record, the report on disk and the HWND protocol on each write.
func openKeymapWindow(t *testing.T, r *root.Root, pid uint32, publish bool) {
	t.Helper()
	exe := windowrec.Exe(r)
	if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, nil, 0600); err != nil {
		t.Fatal(err)
	}
	window := host.Process{PID: pid, Name: nextWindowProgram, Created: 134000000000000000 + uint64(pid)}
	if k, ok := engine.Of(r.InstanceMeta(1)); ok && k == engine.Classic {
		window.Name = root.CurrentPlatform().QEMU
	} else {
		writeWindowRecord(t, r, 1, windowrec.Record{PID: window.PID, Created: window.Created, Engine: "next"})
	}
	snapshotForKeymap = func(*root.Root, int) keymapSnapshot {
		return keymapSnapshot{
			processes: []host.Process{window},
			command: func(p host.Process) ([]string, error) {
				return []string{p.Name, "@mas_1", "-fishtank", "5554"}, nil
			},
			classicQemu:    func(p host.Process) (bool, bool) { return p.PID == pid, false },
			image:          func(host.Process) (string, error) { return exe, nil },
			windowProtocol: func(id, epoch uint32) bool { return id == pid && epoch == 0 },
			findProcess:    func(id uint32) (host.Process, bool) { return window, id == pid },
		}
	}
	if publish {
		path := Path(r, 1)
		report := map[string]any{
			"protocol": 1, "pid": pid, "creationTime": strconv.FormatUint(window.Created, 10),
			"instance": 1, "document": path, "execute": []string{"keymap.v1", guestKeyV1},
			"edit": []string{"keymap.v1", guestKeyV1}, "guestKeys": []string{guestKeyEscape},
		}
		data, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+".capabilities.json", data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	caps, err := CapabilitiesFor(r, 1)
	if err != nil || (caps.Source == "live") != publish || caps.canSaveGuestKey(guestKeyEscape) != publish {
		t.Fatalf("window %d, published=%t: %+v, %v", pid, publish, caps, err)
	}
}

func TestNextDisableAndReopen(t *testing.T) {
	for _, tc := range []string{"explicit disable", "lost receipt", "ordinary action", "replace and undo after reopen", "replace unselected", "classic"} {
		t.Run(tc, func(t *testing.T) {
			r := keymapRoot(t)
			ctx := t.Context()
			previous := snapshotForKeymap
			t.Cleanup(func() { snapshotForKeymap = previous })
			kind := "next"
			if tc == "classic" {
				kind = "classic"
			}
			if err := os.WriteFile(r.MetadataPath(), []byte(`{"instances":{"1":{"engine":"`+kind+`"}}}`), 0600); err != nil {
				t.Fatal(err)
			}
			openKeymapWindow(t, r, 10, true)
			draft := escapeDocument()
			draft.Revision = 0
			if tc == "ordinary action" || tc == "replace unselected" {
				// An inactive guest key profile must not clear the ordinary selection.
				draft.Profiles[0].Bindings[0].Action = Action{Type: "tap", Point: []float64{0.25, 0.75}, DurationMS: 60}
				inactive := escapeDocument().Profiles[0]
				inactive.ID, inactive.Name, inactive.Bindings[0].ID = "other", "Other", "other-pulse"
				draft.Profiles = append(draft.Profiles, inactive)
			}
			saved, err := Save(ctx, r, 1, 0, draft)
			if err != nil {
				t.Fatal(err)
			}
			id := saved.ActiveProfileID
			if tc == "replace and undo after reopen" || tc == "replace unselected" {
				selected := tc == "replace and undo after reopen"
				target, wantID, backupID := id, "", id
				if !selected {
					target, wantID, backupID = saved.Profiles[1].ID, id, ""
				}
				exchange := Exchange{Format: ExchangeFormat, SchemaVersion: SchemaVersion, Profiles: escapeDocument().Profiles}
				replaced, err := Replace(ctx, r, 1, saved.Revision, target, exchange)
				if err != nil || replaced.Enabled == selected || replaced.ActiveProfileID != wantID ||
					replaced.ReplacementBackup == nil || replaced.ReplacementBackup.ActiveProfileID != backupID {
					t.Fatalf("automatic selection: %+v, %v", replaced, err)
				}
				reopened, err := Load(r, 1)
				if err != nil || !reflect.DeepEqual(reopened, replaced) {
					t.Fatalf("backup didn't survive JSON round trip: %+v, %v", reopened, err)
				}
				if attach, err := CheckNextLaunch(r, 1); err != nil || !attach {
					t.Fatalf("reopen must let the new window publish a receipt: attach=%t, %v", attach, err)
				}
				openKeymapWindow(t, r, 11, false)
				if _, err := UndoReplacement(ctx, r, 1, reopened.Revision); errs.CodeOf(err) != errs.NotReady {
					t.Fatalf("undo with stale receipt: %v", err)
				}
				openKeymapWindow(t, r, 11, true)
				restored, err := UndoReplacement(ctx, r, 1, reopened.Revision)
				if err != nil || restored.Revision != reopened.Revision+1 {
					t.Fatalf("cannot undo after a fresh receipt: %+v, %v", restored, err)
				}
				restored.Revision = saved.Revision
				if !reflect.DeepEqual(restored, saved) {
					t.Fatalf("undo did not restore the prior document: %+v, want %+v", restored, saved)
				}
				return
			}
			if tc == "lost receipt" {
				openKeymapWindow(t, r, 11, false)
			}
			saved.Enabled = false // The editor's Disabled option keeps the old ID in the draft.
			if _, err := Save(ctx, r, 1, saved.Revision, saved); err != nil {
				t.Fatal(err)
			}
			disabled, err := Load(r, 1)
			wantID := ""
			if tc == "ordinary action" || tc == "classic" {
				wantID = id
			}
			if err != nil || disabled.Enabled || disabled.ActiveProfileID != wantID || !reflect.DeepEqual(disabled.Profiles, saved.Profiles) {
				t.Fatalf("reloaded after disable: %+v, %v", disabled, err)
			}
			if tc == "classic" {
				return
			}
			if attach, err := CheckNextLaunch(r, 1); err != nil || !attach {
				t.Fatalf("next launch must allow a new receipt: attach=%t, %v", attach, err)
			}

			disabled.Enabled, disabled.ActiveProfileID = true, id
			openKeymapWindow(t, r, 12, false) // Only the old window's report exists.
			if tc != "ordinary action" {
				if _, err := Save(ctx, r, 1, disabled.Revision, disabled); errs.CodeOf(err) != errs.NotReady {
					t.Fatalf("re-enable with stale receipt: %v", err)
				}
			}
			openKeymapWindow(t, r, 12, true)
			enabled, err := Save(ctx, r, 1, disabled.Revision, disabled)
			if err != nil || !enabled.Enabled || enabled.ActiveProfileID != id || !reflect.DeepEqual(enabled.Profiles, saved.Profiles) {
				t.Fatalf("re-enable with fresh receipt: %+v, %v", enabled, err)
			}
		})
	}
}
