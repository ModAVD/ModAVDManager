//go:build windows

// Copyright 2026 jinghero
// SPDX-License-Identifier: AGPL-3.0-or-later

package update

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
)

func TestPrepareHandoffOffline(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	r := writeRoot(t, 36, nil)
	f := newSources(t, 37, zipOf(t, 37, pkgFiles(37, nil), false))
	u := f.updater(r)
	if _, err := u.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.srv.Close()
	st, err := u.PrepareHandoff(context.Background())
	if err != nil || st.PreparedVersion != "v0.37.0" {
		t.Fatalf("valid newer stage must remain usable offline: %+v, %v", st, err)
	}
	if st.CurrentVersion != "v0.36.0" || st.CheckError == "" || len(st.Notices) != 1 || st.Updated {
		t.Fatalf("offline preparation lost its status: %+v", st)
	}
	// Retry uses the same verified stage; install still rechecks it and actually swaps the package offline.
	if _, err := u.PrepareHandoff(context.Background()); err != nil {
		t.Fatal(err)
	}
	st, err = u.Install(context.Background())
	if err != nil || !st.Updated || st.CurrentVersion != "v0.37.0" || st.Phase != phaseIdle {
		t.Fatalf("offline install: %+v, %v", st, err)
	}
}

func TestPrepareHandoffOfflineRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(t *testing.T, u *Updater)
		code string
	}{
		{"no stage", func(t *testing.T, u *Updater) {
			if err := u.l.abortStaging("test"); err != nil {
				t.Fatal(err)
			}
		}, errs.UpdateUnavailable},
		{"changed file", func(t *testing.T, u *Updater) {
			if err := os.WriteFile(filepath.Join(u.l.stageEmulator(), "emulator.exe"), []byte("changed"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, errs.UpdateRejected},
		{"missing marker", func(t *testing.T, u *Updater) {
			if err := os.Remove(u.l.stagedMarker()); err != nil {
				t.Fatal(err)
			}
		}, errs.UpdateRejected},
		{"equal version", func(t *testing.T, u *Updater) { setInstalledHandoffVersion(t, u, "v0.37.0") }, errs.UpdateUnavailable},
		{"older stage", func(t *testing.T, u *Updater) { setInstalledHandoffVersion(t, u, "v0.38.0") }, errs.UpdateUnavailable},
		{"unknown installed version", func(t *testing.T, u *Updater) {
			if err := os.Remove(filepath.Join(u.Root.Dir, manifestName)); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(u.l.emulator(), "source.properties"), []byte("Pkg.BuildId=mas-999\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, errs.UpdateUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withSettings(t, SourceGitHub, "")
			u := newSources(t, 37, zipOf(t, 37, pkgFiles(37, nil), false)).updater(writeRoot(t, 36, nil))
			if _, err := u.Prepare(context.Background()); err != nil {
				t.Fatal(err)
			}
			tc.edit(t, u)
			u.githubAPI += "/offline" // local fixture answers 404; no real source is contacted
			st, err := u.PrepareHandoff(context.Background())
			if errs.CodeOf(err) != tc.code || st.Updated {
				t.Fatalf("status %+v, error %v, want %s", st, err, tc.code)
			}
			if tc.code == errs.UpdateRejected && st.Phase != phaseIdle {
				t.Fatalf("bad stage was retained: %+v", st)
			}
		})
	}
}

func setInstalledHandoffVersion(t *testing.T, u *Updater, version string) {
	t.Helper()
	data := strings.ReplaceAll(string(manifestFor(36, pkgFiles(36, nil))), "v0.36.0", version)
	if err := os.WriteFile(filepath.Join(u.Root.Dir, manifestName), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareHandoffKeepsCancellationAndOtherErrors(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	u := newSources(t, 37, zipOf(t, 37, pkgFiles(37, nil), false)).updater(writeRoot(t, 36, nil))
	if _, err := u.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := u.PrepareHandoff(ctx); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("canceled: %v", err)
	}
	u.Opt.AutoMASVersion = "1.0.0"
	if _, err := u.PrepareHandoff(context.Background()); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("version requirement: %v", err)
	}
	u.Opt.AutoMASVersion = ""
	lock, err := u.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	started := time.Now()
	if _, err := u.PrepareHandoff(context.Background()); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("update lock: %v", err)
	}
	// The conflicting lock is never released by the fixture. The real writer
	// must wait for its configured bound, not return immediately or hang.
	if elapsed := time.Since(started); elapsed < windowsUpdateLockWait-100*time.Millisecond ||
		elapsed > windowsUpdateLockWait+time.Second {
		t.Fatalf("busy update spent %v waiting for a %v lock deadline", elapsed, windowsUpdateLockWait)
	}
}

func TestInstallWaitsForBriefRetainedReceiptLock(t *testing.T) {
	u := e33Updater(t)
	if err := nextRetentionStage(t, u, 37, nil, nil); err != nil {
		t.Fatal(err)
	}
	// This is the actual lock used by the non-blocking version writer.
	reader, ok, err := host.TryLock(u.l.lock())
	if err != nil || !ok {
		t.Fatalf("fixture reader could not take the root lock: %v", err)
	}
	defer reader.Unlock()
	type result struct {
		status *Status
		err    error
	}
	done := make(chan result, 1)
	started := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() {
		close(started)
		st, err := u.InstallHandoff(ctx)
		done <- result{st, err}
	}()
	<-started
	select {
	case out := <-done:
		t.Fatalf("install did not wait for the briefly held reader lock: %+v / %v", out.status, out.err)
	case <-time.After(150 * time.Millisecond):
	}
	reader.Unlock()
	select {
	case out := <-done:
		if out.err != nil || !out.status.Updated || out.status.CurrentVersion != "v0.37.0" {
			t.Fatalf("install did not continue when the reader released its lock: %+v / %v", out.status, out.err)
		}
	case <-ctx.Done():
		t.Fatal("install did not finish")
	}
}

func TestInstallCancelsWhileWaitingForUpdateLock(t *testing.T) {
	u := e33Updater(t)
	if err := nextRetentionStage(t, u, 37, nil, nil); err != nil {
		t.Fatal(err)
	}
	l, ok, err := host.TryLock(u.l.lock())
	if err != nil || !ok {
		t.Fatalf("fixture lock: %v", err)
	}
	defer l.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	st, err := u.InstallHandoff(ctx)
	if errs.CodeOf(err) != errs.Canceled || st.Updated || time.Since(start) >= windowsUpdateLockWait {
		t.Fatalf("install did not cancel before lock timeout: %v, %v", time.Since(start), err)
	}
	if err := u.l.checkStaged(u.l.readState()); err != nil {
		t.Fatal(err)
	}
}

func TestInstallHandoffEmitsRetentionByteProgress(t *testing.T) {
	u := e33Updater(t)
	registerClassic(t, u.Root)
	if err := nextRetentionStage(t, u, 37, nil, nil); err != nil {
		t.Fatal(err)
	}
	var marks []Progress
	u.Opt.Progress = func(p Progress) {
		if p.Stage == "installing" && p.Total > 0 {
			marks = append(marks, p)
		}
	}
	if st, err := u.InstallHandoff(t.Context()); err != nil || !st.Updated {
		t.Fatalf("install: %+v %v", st, err)
	}
	if len(marks) < 3 || marks[0].Done != 0 || marks[len(marks)-1].Done != marks[0].Total ||
		marks[len(marks)-1].Percent != 100 {
		t.Fatalf("retention progress: %+v", marks)
	}
	for i, p := range marks {
		if p.Total != marks[0].Total || p.Message != "正在保留已安装的经典引擎" || i > 0 && p.Done <= marks[i-1].Done {
			t.Fatalf("unstable retention progress: %+v", marks)
		}
	}
}
