package emu

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/instsettings"
)

func TestAfterBootNextPlaySyncsRenderRefresh(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	fakeNextQemu(t)
	fastDebloatWait(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	if !inst.NextPlay() {
		t.Fatal("fixture is not a Next Play instance")
	}
	inst.Config.Set("hw.lcd.vsync", "300")
	if inst.FPS() != 300 {
		t.Fatalf("fixture fps = %d, want 300", inst.FPS())
	}
	backup := "null"
	rates := "null\nnull"
	var refreshWrites, modeWrites int
	switching := "1"
	var mu sync.Mutex
	f := &nextBootFake{discard: 4096}
	m.ADB.Exec = func(ctx context.Context, args []string, stdout, stderr io.Writer) int {
		mu.Lock()
		defer mu.Unlock()
		cmd := strings.Join(args, " ")
		switch {
		case strings.Contains(cmd, "put secure modavd_refresh_rate_backup null:null"):
			backup = "null:null"
			fmt.Fprintln(stdout, backup)
		case strings.Contains(cmd, "delete secure modavd_refresh_rate_backup"):
			backup = "null"
		case strings.Contains(cmd, "get secure modavd_refresh_rate_backup"):
			fmt.Fprintln(stdout, backup)
		case strings.Contains(cmd, "get system peak_refresh_rate"):
			fmt.Fprintln(stdout, rates)
		case strings.Contains(cmd, "put system peak_refresh_rate 300.0 && settings --user 0 put system min_refresh_rate 300.0"):
			refreshWrites++
			rates = "300.0\n300.0"
		case strings.Contains(cmd, "delete system peak_refresh_rate && settings --user 0 delete system min_refresh_rate"):
			refreshWrites++
			rates = "null\nnull"
		case strings.Contains(cmd, "cmd display get-match-content-frame-rate-pref"):
			fmt.Fprintln(stdout, "Match content frame rate type: "+switching)
		case strings.Contains(cmd, "cmd display set-match-content-frame-rate-pref 0"):
			modeWrites++
			switching = "0"
		default:
			return f.exec(ctx, args, stdout, stderr)
		}
		return 0
	}
	run := func(mode bootSetup) {
		t.Helper()
		if _, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), mode, "", time.Time{}, "", "", &progressor{}); err != nil {
			t.Fatal(err)
		}
	}
	run(setupLaunched)
	if refreshWrites != 1 || modeWrites != 1 || switching != "0" || backup != "null:null" || rates != "300.0\n300.0" {
		t.Fatalf("Next Play boot did not apply a backed-up refresh preference: writes=%d modeWrites=%d switching=%q backup=%q rates=%q", refreshWrites, modeWrites, switching, backup, rates)
	}
	rates = "90.0\n90.0"
	run(setupAdopted)
	if refreshWrites != 1 || modeWrites != 1 || rates != "90.0\n90.0" {
		t.Fatalf("ordinary adoption overwrote guest refresh settings: writes=%d modeWrites=%d rates=%q", refreshWrites, modeWrites, rates)
	}

	// A new cold boot at 60 Hz restores the original raw preferences. The
	// mode policy is runtime-only, so the fresh framework starts unpinned.
	inst.Config.Set("hw.lcd.vsync", "60")
	switching = "1"
	run(setupLaunched)
	if refreshWrites != 2 || modeWrites != 1 || switching != "1" || backup != "null" || rates != "null\nnull" {
		t.Fatalf("60 Hz cold boot did not restore: writes=%d modeWrites=%d switching=%q backup=%q rates=%q", refreshWrites, modeWrites, switching, backup, rates)
	}
}
