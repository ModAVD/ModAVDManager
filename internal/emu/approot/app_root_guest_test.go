package approot

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/guestpatch"
	"modavd/internal/kernelsu"
	"modavd/internal/root"
)

func TestAppRootKeepsNewerManager(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	s := &Service{Root: r}
	profile := &kernelsu.WindowsX64API37Profile
	orig := profile.Files
	t.Cleanup(func() { profile.Files = orig })
	profile.Files = slices.Clone(orig)
	digest := guestpatch.SHA256Hex([]byte("test"))
	for j, f := range profile.Files {
		if f.IsManager {
			profile.Files[j].Size = 4
			profile.Files[j].SHA256 = digest
		}
	}
	apk := filepath.Join(profile.NextDir(r.EngineEmulatorDir()), "manager.apk")
	if err := os.MkdirAll(filepath.Dir(apk), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(apk, []byte("test"), 0o644); err != nil {
		t.Fatal(err)
	}
	const code = kernelsu.NextManagerVersionCode
	for _, f := range profile.Files {
		if f.IsManager && !strings.HasSuffix(f.DownloadURL, fmt.Sprintf("_%d-release.apk", code)) {
			t.Fatalf("check bundled versionCode for %s", f.DownloadURL)
		}
	}
	version := func(n int) string { return fmt.Sprintf("package:%s versionCode:%d", ManagerPackage, n) }
	for _, tc := range []struct {
		name  string
		reply adb.Result
		keep  bool
	}{
		{"newer", adb.Result{Out: version(code + 1)}, true},
		{"equal but different APK", adb.Result{Out: version(code)}, false},
		{"older", adb.Result{Out: version(code - 1)}, false},
		{"other package", adb.Result{Out: "package:" + ManagerPackage + ".other versionCode:99999"}, false},
		{"bad reply", adb.Result{Out: version(code+1) + "?"}, false},
		{"failed probe", adb.Result{Code: 1, Out: version(code + 1)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pushes := 0
			g := GuestIO{
				Shell: func(cmd string, _ time.Duration) adb.Result {
					switch cmd {
					case ManagerList:
						return adb.Result{Out: "package:" + ManagerPackage}
					case ManagerHash:
						return adb.Result{Out: strings.Repeat("1", 64) + " base.apk"}
					case ManagerVersion:
						return tc.reply
					}
					if !strings.HasPrefix(cmd, "rm -f ") {
						t.Fatalf("unexpected command: %s", cmd)
					}
					return adb.Result{}
				},
				ADB: func(_ time.Duration, args ...string) adb.Result {
					if args[0] != "push" {
						t.Fatalf("unexpected adb: %v", args)
					}
					pushes++
					return adb.Result{Code: 1, Out: "mock push refused"}
				},
			}
			if err := s.installAppRoot(1, g); (err == nil) != tc.keep || (pushes == 0) != tc.keep {
				t.Fatalf("pushes=%d, err=%v", pushes, err)
			}
		})
	}
}
