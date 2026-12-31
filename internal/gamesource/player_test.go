// SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
)

func TestPlayerSharedBrowseAndImport(t *testing.T) {
	var starts, stops, polls int
	var created time.Time
	engineCreated := func(pid uint32) time.Time {
		if pid == 91 {
			return time.Time{}
		}
		if pid != 42 {
			t.Errorf("unexpected engine pid %d", pid)
		}
		return created
	}
	i := installation{engineCreated: engineCreated, kind: "mumu", exe: filepath.Join(t.TempDir(), "shell", "fixture"), run: func(_ context.Context, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "info -v all":
			if starts == 0 {
				return []byte(mumuOffDict), nil
			}
			polls++
			if polls == 1 {
				return []byte(`{"index":0,"name":"MuMu","is_process_started":true,"pid":91}`), nil
			}
			return []byte(strings.Replace(mumuReadyDict, `"index"`, `"pid":42,"index"`, 1)), nil
		case "control -v 0 launch":
			starts++
			created = time.Now()
		case "control -v 0 shutdown":
			stops++
		default:
			t.Fatalf("unexpected command %v", args)
		}
		return []byte(`{"errcode":0}`), nil
	}}
	s := Source{Kind: "mumu", Install: i.id(), BrowseID: "first"}
	if _, _, err := i.acquire(t.Context(), s, false); err == nil || starts != 0 {
		t.Fatal("estimate started player")
	}
	// Both pages first read the stopped source. Neither keeps a disk
	// handle open when the first folder needs to start the player.
	key := playerKey(i, s)
	for _, id := range []string{"first", "second"} {
		_, release, err := reservePlayer(key, true, id)
		if err != nil {
			t.Fatal(err)
		}
		browse(key, id, true)
		release()
	}
	_, done, err := i.acquire(t.Context(), s, true)
	if err != nil {
		t.Fatal(err)
	}
	browse(key, s.BrowseID, true)
	done()
	done()
	if starts != 1 || stops != 0 {
		t.Fatalf("after browsing: starts %d stops %d", starts, stops)
	}
	// Successive folder reads and a second page share the same boot.
	for _, id := range []string{"first", "first"} {
		s.BrowseID = id
		_, finish, err := i.acquire(t.Context(), s, true)
		if err != nil {
			t.Fatal(err)
		}
		browse(key, id, true)
		finish()
	}
	browse(key, "first", false)
	if stops != 0 {
		t.Fatal("closed another page's player")
	}
	s.BrowseID = "second"
	_, folder, err := i.acquire(t.Context(), s, true)
	if err != nil {
		t.Fatal(err)
	}
	browse(key, s.BrowseID, true)
	folder()
	_, next, err := i.acquire(t.Context(), s, true)
	if err != nil {
		t.Fatal(err)
	}
	browse(key, s.BrowseID, false)
	browse(key, s.BrowseID, true) // response arrived after dialog closed
	if stops != 0 {
		t.Fatal("stopped during import")
	}
	next()
	if starts != 1 || stops != 1 {
		t.Fatalf("starts %d stops %d", starts, stops)
	}
	_, user, err := i.acquire(t.Context(), s, true)
	if err != nil {
		t.Fatal(err)
	}
	user()
	if stops != 1 {
		t.Fatal("stopped user's existing instance")
	}
}

func TestPlayerShutdownChecksRunningBoot(t *testing.T) {
	created := time.Now()
	engineCreated := func(uint32) time.Time { return created }
	for _, tc := range []struct {
		pid             uint32
		start, observed time.Time
		stop            bool
	}{
		{43, created, created, false},
		{42, created, created.Add(time.Second), false},
		{42, created, time.Time{}, false},
		{42, created.Add(time.Second), created, false},
		{42, created, created, true},
	} {
		stopped := false
		i := installation{engineCreated: engineCreated, kind: "ldplayer", run: func(_ context.Context, args ...string) ([]byte, error) {
			switch strings.Join(args, " ") {
			case "list2":
				return []byte("2,LD,0,0,1,11,42"), nil
			case "quit --index 2":
				stopped = true
			default:
				t.Fatalf("unexpected command %v", args)
			}
			return nil, nil
		}}
		boot := playerBoot{install: i, source: Source{Kind: "ldplayer", Index: 2}, started: tc.start, pid: tc.pid, created: tc.observed}
		boot.shutdown()
		if stopped != tc.stop {
			t.Errorf("stopped=%v for %+v", stopped, tc)
		}
	}
}

func TestCancelledPlayerLaunchCleansUpObservedBoot(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var created time.Time
	engineCreated := func(uint32) time.Time { return created }
	stops, checks := 0, 0
	i := installation{engineCreated: engineCreated, kind: "mumu", exe: filepath.Join(t.TempDir(), "shell", "fixture"), run: func(c context.Context, args ...string) ([]byte, error) {
		if c.Err() != nil {
			t.Fatal("cleanup used canceled context")
		}
		switch strings.Join(args, " ") {
		case "info -v all":
			if created.IsZero() {
				return []byte(mumuOffDict), nil
			}
			checks++
			if checks == 1 {
				return nil, errors.New("temporary listing failure")
			}
			return []byte(`{"index":0,"name":"MuMu","is_process_started":true,"headless_pid":42}`), nil
		case "control -v 0 launch":
			cancel()
			if _, bounded := c.Deadline(); !bounded || c.Err() != nil {
				t.Fatal("launch was not independently bounded")
			}
			created = time.Now()
		case "control -v 0 shutdown":
			stops++
		default:
			t.Fatalf("unexpected command %v", args)
		}
		return []byte(`{"errcode":0}`), nil
	}}
	if _, _, err := i.acquire(ctx, Source{Kind: "mumu"}, true); errs.CodeOf(err) != errs.Canceled || stops != 1 || checks != 3 {
		t.Fatalf("err=%v,stops=%d", err, stops)
	}
}

func TestPlayerIdleDeadlineHonorsRenewal(t *testing.T) {
	key := Source{Kind: "mumu", Install: "fixture"}
	request := func(id string) {
		t.Helper()
		_, release, err := reservePlayer(key, false, id)
		if err != nil {
			t.Fatal(err)
		}
		browse(key, id, true)
		release()
	}
	request("first")
	old := playerUses.dialogs[key]["first"].timer
	request("second")
	other := playerUses.dialogs[key]["second"].timer
	request("first")
	playerUses.Lock()
	expire(key, "first", old)
	if playerUses.dialogs[key]["first"] == nil || playerUses.dialogs[key]["second"].timer != other {
		t.Fatal("incorrect idle renewal")
	}
	other.Stop()
	playerUses.Lock()
	expire(key, "second", other)
	if len(playerUses.dialogs[key]) != 1 || playerUses.dialogs[key]["first"] == nil {
		t.Fatal("expired the wrong dialog")
	}
	browse(key, "first", false)
	playerUses.Lock()
	defer playerUses.Unlock()
	if playerUses.bySource[key] != nil {
		t.Fatal("player retained after last dialog closed")
	}
}

func TestPlayerNeverAdoptsReplacementBoot(t *testing.T) {
	const starting = `{"index":0,"name":"MuMu","is_process_started":true}`
	ready := strings.Replace(mumuReadyDict, `"index"`, `"pid":42,"index"`, 1)
	for _, tc := range []struct {
		name            string
		observations    []string
		late, wantReady bool
	}{
		{"failed", []string{strings.Replace(ready, `"pid"`, `"launch_err_code":3,"pid"`, 1)}, false, false},
		{"missing", []string{"{}"}, false, false},
		{"stopped", []string{starting, mumuOffDict}, false, false},
		{"initially off", []string{mumuOffDict, mumuOffDict, starting, ready}, true, true},
		{"late birth", []string{ready}, true, true},
		{"no process flag", []string{strings.Replace(ready, `"is_process_started":true,`, "", 1)}, false, true},
		{"PID changes before ready", []string{strings.Replace(starting, `"index"`, `"pid":41,"index"`, 1), ready}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var birth time.Time
			rows := append([]string{mumuOffDict}, tc.observations...)
			i := installation{kind: "mumu", exe: filepath.Join(t.TempDir(), "shell", "fixture"),
				engineCreated: func(uint32) time.Time { return birth },
				run: func(_ context.Context, args ...string) ([]byte, error) {
					switch strings.Join(args, " ") {
					case "info -v all":
						if len(rows) == 0 {
							return []byte(ready), nil
						}
						row := rows[0]
						rows = rows[1:]
						return []byte(row), nil
					case "control -v 0 launch":
						birth = time.Now()
						if tc.late {
							birth = birth.Add(time.Minute)
						}
						return []byte(`{"errcode":0}`), nil
					default:
						t.Fatalf("unexpected command %v", args)
						return nil, nil
					}
				}}
			_, release, err := i.acquire(t.Context(), Source{Kind: i.kind}, true)
			if release != nil {
				release()
			}
			if (err == nil) != tc.wantReady || len(rows) != 0 {
				t.Fatalf("err=%v, unobserved rows=%d", err, len(rows))
			}
		})
	}
}

func TestCanceledLDAcknowledgmentDoesNotAdoptLaterBoot(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var launched bool
	var created time.Time
	i := installation{kind: "ldplayer", exe: filepath.Join(t.TempDir(), "ldconsole.exe"),
		engineCreated: func(uint32) time.Time { return created },
		run: func(_ context.Context, args ...string) ([]byte, error) {
			switch strings.Join(args, " ") {
			case "list2":
				if !launched {
					return []byte("2,LD,0,0,0,-1,-1"), nil
				}
				created = time.Now()
				return []byte("2,LD,0,0,0,11,42"), nil
			case "launch --index 2":
				launched = true
				cancel()
			default:
				t.Fatalf("unexpected command %v", args)
			}
			return nil, nil
		}}
	_, _, err := i.acquire(ctx, Source{Kind: i.kind, Index: 2}, true)
	if errs.CodeOf(err) != errs.Canceled || created.IsZero() {
		t.Fatalf("err=%v, created=%v", err, created)
	}
}

func TestPlayerDoesNotLaunchWithOfflineReaders(t *testing.T) {
	key := Source{Kind: "mumu", Install: "test-offline-readers", Index: 42}
	_, first, err := reservePlayer(key, true, "")
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	_, other, err := reservePlayer(key, true, "")
	if err != nil {
		t.Fatal(err)
	}
	defer other()
	first()
	if _, _, err := reservePlayer(key, false, ""); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("launch with open disk: %v", err)
	}
	other()
	_, end, err := reservePlayer(key, false, "")
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	if _, _, err := reservePlayer(key, true, ""); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("disk during launch: %v", err)
	}
}
