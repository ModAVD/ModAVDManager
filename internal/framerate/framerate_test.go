package framerate

import (
	"testing"
	"time"
)

// dump17 is a trimmed real dump of an Android 17 guest: the global block, then a game's surface, its (hardly changing)
// window and a system layer.
const dump17 = `SurfaceFlinger TimeStats:
Legacy stats are as follows:
statsStart = 1797755140
statsEnd = 1797755200
totalFrames = 1510
presentToPresent histogram is as below:
0ms=0 16ms=321
displayRefreshRate = 60 fps
renderRate = 60 fps
uid = 10239
layerName = 5d9c4fb SurfaceView[com.example.game/com.example.sdk.MainActivity](BLAST)#121
packageName =
totalFrames = 1500
droppedFrames = 0
averageFPS = 61.664
present2present histogram is as below:
0ms=0 16ms=1200 17ms=200 33ms=60 98ms=3 100ms=30 1000ms=7
latch2present histogram is as below:
0ms=12 1000ms=469
layerName = 77aa01b com.example.game/com.example.sdk.MainActivity#118
packageName =
totalFrames = 4
averageFPS = 0.1
present2present histogram is as below:
1000ms=4
layerName = StatusBar#88
packageName =
totalFrames = 6
averageFPS = 0.1
present2present histogram is as below:
1000ms=5
layerName = none
packageName =
totalFrames = 0
`

func TestNewSample(t *testing.T) {
	at := time.Date(2026, 12, 24, 17, 3, 0, 0, time.UTC)
	s, ok := NewSample(dump17, at, 42, time.Minute)
	if !ok || s.Time != "2026-12-24T17:03:00Z" || s.QemuPID != 42 || s.WindowS != 60 || len(s.Apps) != 2 {
		t.Fatalf("sample %+v ok=%t", s, ok)
	}
	// The game's own surface, not its window, and only the present-to-present histogram.
	if want := (App{App: "com.example.game", Frames: 1500, FPS: 25, P50MS: 16, P95MS: 33, Slow: 37, MaxMS: 1000}); s.Apps[0] != want {
		t.Errorf("game %+v, want %+v", s.Apps[0], want)
	}
	if s.Apps[1].App != "StatusBar" || s.Apps[1].FPS != 0.1 {
		t.Errorf("system layer %+v", s.Apps[1])
	}
}

func TestNewSampleWindow(t *testing.T) {
	at := time.Unix(1797755200, 0)
	for name, c := range map[string]struct {
		out     string
		elapsed time.Duration
		ok      bool
		window  int
	}{
		"dump's own window":                   {"statsStart = 100\nstatsEnd = 145\n", time.Minute, true, 45},
		"a longer one after a skipped sample": {"statsStart = 100\nstatsEnd = 220\n", 2 * time.Minute, true, 120},
		"no start: the time since the last":   {"statsStart = 0\nstatsEnd = 145\n", time.Minute, true, 60},
		"the guest's clock jumped meanwhile":  {"statsStart = 100\nstatsEnd = 40000\n", time.Minute, true, 60},
		"the clock went back":                 {"statsStart = 145\nstatsEnd = 100\n", time.Minute, true, 60},
		"never an empty window":               {"statsStart = 100\nstatsEnd = 100\n", 0, true, 1},
		"CRLF from an old adb":                {"statsStart = 100\r\nstatsEnd = 145\r\n", time.Minute, true, 45},
		"no dump":                             {"Can't find service: SurfaceFlinger\n", time.Minute, false, 0},
		"nothing":                             {"", time.Minute, false, 0},
	} {
		s, ok := NewSample(c.out, at, 1, c.elapsed)
		if ok != c.ok || s.WindowS != c.window || len(s.Apps) != 0 {
			t.Errorf("%s: %+v ok=%t, want window %d ok=%t", name, s, ok, c.window, c.ok)
		}
	}
}

func TestAppOf(t *testing.T) {
	for layer, want := range map[string]string{
		"5d9c4fb SurfaceView[com.example.game/com.example.sdk.MainActivity](BLAST)#121":   "com.example.game",
		"com.android.settings/com.android.settings.homepage.SettingsHomepageActivity#201": "com.android.settings",
		"77aa01b NavigationBar0#74": "NavigationBar0",
		"StatusBar#88":              "StatusBar",
	} {
		if got := AppOf(layer); got != want {
			t.Errorf("%q: %q, want %q", layer, got, want)
		}
	}
}

func TestPercentiles(t *testing.T) {
	if _, _, ok := Percentiles(map[int]int{}); ok {
		t.Error("empty histogram gave percentiles")
	}
	med, p95, _ := Percentiles(map[int]int{16: 90, 33: 5, 50: 5})
	if med != 16 || p95 != 33 {
		t.Errorf("med %d p95 %d, want 16 33", med, p95)
	}
	med, p95, _ = Percentiles(map[int]int{16: 90, 33: 4, 50: 6})
	if med != 16 || p95 != 50 {
		t.Errorf("med %d p95 %d, want 16 50", med, p95)
	}
}
