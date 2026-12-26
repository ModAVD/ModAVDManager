//go:build windows

package report

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The whole collection: the game's section after the emulator logs, the saved kernel log in logs\, and the live
// kernel log of every running instance (ModAVD/ModAVD#89).
func TestCollectArknightsAndKernelLogs(t *testing.T) {
	f := newFixture(t, "full", testTempDir(t), "")
	guardDials(t, f.adbPort)
	setLimits(t, f.sc)
	saved := logCapBytes
	t.Cleanup(func() { logCapBytes = saved })
	logCapBytes = 64 << 20
	var l fakeLogcat
	l.procStart("16:00:00.000", 3001, arkPkg, arkPkg)
	l.initFailed("16:00:05.000", 3001, arkInitDeep, arkReload)
	logs := filepath.Join(f.root, "logs")
	kernel := "# 实例 1 关机前的客体内核日志，读于 2026-01-02T03:04:05+01:00；来源 adb shell su 0 logcat -b kernel -d\n\n<6>[    0.000000] Linux version\n"
	for name, text := range map[string]string{
		"logcat-mas_1-20991231-235959.txt": l.text(),
		"mas_1-20991231-235959-kernel.txt": kernel,
	} {
		if err := os.MkdirAll(logs, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(logs, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res, _, files := runCollect(t, f)
	for _, w := range []string{
		"mas_1：关机前的内核日志 1 份（取最新 3 份）",
		"\r\n== " + sectionArknights + " ==\r\n",
		"  mas_1 11-29 16:00:00.000 pid 3001：重载失败；Init failed 16:00:05.000 B（点开始后的重载）\r\n",
	} {
		if !strings.Contains(res.Summary, w) {
			t.Errorf("no %q in summary:\n%s", w, res.Summary)
		}
	}
	if strings.Index(res.Summary, "== "+sectionArknights+" ==") < strings.Index(res.Summary, `== 模拟器日志（logs\） ==`) {
		t.Error("the game's section is before the emulator logs")
	}
	if string(files["logs/mas_1-20991231-235959-kernel.txt"]) != kernel {
		t.Error("the saved kernel log is not in the package")
	}
	for _, name := range []string{"live/mas_1-dmesg.txt", "live/mas_3-dmesg.txt"} {
		if _, ok := files[name]; !ok {
			t.Errorf("no %s", name)
		}
	}
}

// A watch record written after logs\logcat was copied is still classified: before the section reads the logcats,
// the running instance's logcat is taken fresh, so the raw text and the summary of the same ZIP both show it,
// without full diagnostics.
func TestCollectCarriesFreshResWatch(t *testing.T) {
	f := newFixture(t, "full", testTempDir(t), "")
	guardDials(t, f.adbPort)
	setLimits(t, f.sc)
	// Only the registered Next instance may supply a fresh snapshot.
	if err := os.WriteFile(filepath.Join(f.root, "mas-avd.json"), fmt.Appendf(nil, "{\"adbServerPort\":%d,\"instances\":{\"1\":{\"engine\":\"next\"}}}", f.adbPort), 0600); err != nil {
		t.Fatal(err)
	}
	writeRegistration(t, f.getenv("LOCALAPPDATA"), 4100, filepath.Join(f.root, "avd", "mas_1.avd"), 20010)
	// no logcat on disk: only the fresh snapshot can carry the watch record
	old, err := filepath.Glob(filepath.Join(f.root, "logs", "logcat-*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range old {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	var l fakeLogcat
	l.procStart("16:00:00.000", 3001, arkPkg, arkPkg)
	l.watch("16:00:05.100", "Init failed 现场 begin pid=3001")
	l.watch("16:00:05.102", "hot_update_list.json size=12345")
	l.watch("16:00:05.103", "Init failed 现场 end")
	raw := l.text()
	s := f.adb.data.Serials["emulator-20010"]
	if s.Shell == nil {
		s.Shell = map[string]scenarioShell{}
	}
	// the recorded AOSP adb request of adbLive's logcat kind, independent of the quoting helper
	s.Shell["export ANDROID_LOG_TAGS=''; exec logcat '-d' '-v' 'threadtime' '-b' 'main,system,crash,events'"] = scenarioShell{Out: raw}
	f.adb.data.Serials["emulator-20010"] = s

	res, _, files := runCollect(t, f)
	const entry = "logs/logcat-mas_1-20260115-120000-live.txt"
	if got := string(files[entry]); got != raw {
		t.Errorf("%s = %q, want the fresh logcat", entry, got)
	}
	summary := summaryOf(t, files)
	if summary != res.Summary {
		t.Error("summary.txt and the result differ")
	}
	block := strings.Split(raw, "\n")
	for _, want := range []string{
		"  mas_1：现场 logcat 已补采（logs\\" + filepath.Base(entry) + "，",
		"  mas_1：" + filepath.Base(entry) + " 第 2 行起",
		"    " + block[1], // the begin line, as it is
		"    " + block[3], // the end line
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary lacks %q:\n%s", want, summary)
		}
	}
}

// The report ZIP, not just the stack classifier, must distinguish the
// initial hot-update screen in ModAVD/ModAVD#780 from the login reload.
func TestCollectArknightsInitialCheckIsNotReload(t *testing.T) {
	f := newFixture(t, "full", testTempDir(t), "")
	guardDials(t, f.adbPort)
	setLimits(t, f.sc)
	saved := logCapBytes
	t.Cleanup(func() { logCapBytes = saved })
	logCapBytes = 64 << 20
	logs := filepath.Join(f.root, "logs")
	const name = "logcat-mas_1-20991231-235959.txt"
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logs, name), []byte(arkInitialCheckAndReload()), 0o644); err != nil {
		t.Fatal(err)
	}
	res, _, files := runCollect(t, f)
	summary := summaryOf(t, files)
	if summary != res.Summary {
		t.Error("summary.txt and CollectResult.Summary differ")
	}
	raw := string(files["logs/"+name])
	if !strings.Contains(raw, arkInitialChecked) || !strings.Contains(raw, arkChecked) {
		t.Error("report ZIP does not carry both original stack markers")
	}
	assertArkInitialCheckAndReload(t, summary)
}
