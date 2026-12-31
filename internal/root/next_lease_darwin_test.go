//go:build darwin && arm64 && cgo

package root

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func leaseFixture(t *testing.T) *Root {
	t.Helper()
	r, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, MetadataFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareNextHome(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(r.AvdHome(), AvdName(0)+".avd"), r.EngineEmulatorDir(), r.CoreDir()} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestNextLeaseTransitions(t *testing.T) {
	r := leaseFixture(t)
	l, err := r.NewNextLease(0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadNextLease(0); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	check := func(phase string) {
		t.Helper()
		l.Phase = phase
		if err := r.WriteNextLease(l); err != nil {
			t.Fatal(err)
		}
		got, err := r.ReadNextLease(0)
		if err != nil || got != l {
			t.Fatalf("read phase %s: %+v %v", phase, got, err)
		}
		info, err := os.Lstat(r.NextLeasePath(0))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("unsafe lease %v %v", info, err)
		}
	}
	check("intent")
	l.Launcher = NextProcess{PID: 10, Created: 30}
	check("launching")
	l.QEMU = NextProcess{PID: 11, Created: 31}
	check("bound")
	l.BootID = "0023bfed-4357-4ef2-9bad-99f255c3074f"
	check("ready")
	check("draining")
	for _, mutate := range []func(*NextLease){
		func(l *NextLease) { l.Launcher.Created = 0 },
		func(l *NextLease) { l.QEMU.PID = l.Launcher.PID },
		func(l *NextLease) { l.QEMU.Created = l.Launcher.Created - 1 },
		func(l *NextLease) { l.BootID = "" },
		func(l *NextLease) { l.Phase = "ready-unknown" },
		func(l *NextLease) { l.LaunchID = "" },
	} {
		bad := l
		mutate(&bad)
		if err := r.WriteNextLease(bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
		if got, err := r.ReadNextLease(0); err != nil || got != l {
			t.Fatal("damaged existing lease")
		}
	}
	if err := r.ReleaseNextLease(0); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadNextLease(0); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestNextLeaseRejectsConflictingTargets(t *testing.T) {
	r := leaseFixture(t)
	lease, err := r.NewNextLease(0)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.WriteNextLease(lease); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(r.NextLeasePath(0))
	if err != nil {
		t.Fatal(err)
	}
	fresh := leaseFixture(t)
	if err := os.WriteFile(fresh.NextLeasePath(0), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.ReadNextLease(0); err == nil {
		t.Fatal("accepted another root's lease")
	}
	if err := os.WriteFile(filepath.Join(r.Dir, MetadataFile), []byte("{\"portBase\":21200,\"adbServerPort\":21250,\"scriptAdbServerPort\":21249}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadNextLease(0); err == nil {
		t.Fatal("accepted a changed plan")
	}
	if err := os.Symlink(r.NextLeasePath(0), r.NextLeasePath(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadNextLease(1); err == nil {
		t.Fatal("accepted symlink")
	}
	for i, data := range []string{"{", strings.Repeat(" ", 16385), ""} {
		if err := os.WriteFile(r.NextLeasePath(0), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := r.ReadNextLease(0); err == nil {
			t.Fatalf("accepted invalid file %d", i)
		}
	}
}

func TestNextHomeResolvesOnlyTheSelectedRoot(t *testing.T) {
	r := leaseFixture(t)
	alias := filepath.Join(t.TempDir(), "linked workspace")
	if err := os.Symlink(r.Dir, alias); err != nil {
		t.Fatal(err)
	}
	linked, err := Resolve(alias)
	if err != nil {
		t.Fatal(err)
	}
	if linked.Dir != r.Dir || linked.NextTemp() != r.NextTemp() || linked.NextLeasePath(0) != r.NextLeasePath(0) {
		t.Fatalf("linked root produced different private paths: %s vs %s", linked.Dir, r.Dir)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), alias); err != nil {
		t.Fatal(err)
	}
	if linked.NextHome() != r.NextHome() || linked.PrepareNextHome() != nil {
		t.Fatal("retargeting a link changed the running workspace")
	}
}

func TestNextHomeIsolation(t *testing.T) {
	r := leaseFixture(t)
	if r.ShareDefaultAdbServer() {
		t.Fatal("shared default")
	}
	for _, port := range []int{r.AdbServerPort(), r.ScriptAdbServerPort()} {
		env := map[string]string{}
		entries := r.NextEnvironment([]string{"HOME=/foreign", "HOME=other", "TMPDIR=/tmp", "ADB_SERVER_SOCKET=bad", "ADB_VENDOR_KEYS=bad",
			"ANDROID_ADB_SERVER_ADDRESS=bad", "ANDROID_ADB_SERVER_PORT=5037", "ADB_USB=1", "ADB_MDNS=1", "ANDROID_AVD_HOME=other", "ANDROID_SERIAL=other",
			"ANDROID_EMU_ENABLE_CRASH_REPORTING=1", "ADB_TRACE=all", "DYLD_INSERT_LIBRARIES=other", LaunchIDEnv + "=stale", "LANG=en_US.UTF-8"}, port)
		for _, entry := range entries {
			k, v, _ := strings.Cut(entry, "=")
			if _, ok := env[k]; ok {
				t.Errorf("duplicate %s", k)
			}
			env[k] = v
		}
		for _, k := range []string{"ADB_SERVER_SOCKET", "ADB_VENDOR_KEYS", "ANDROID_ADB_SERVER_ADDRESS", "ANDROID_SERIAL", "ADB_TRACE", "DYLD_INSERT_LIBRARIES", LaunchIDEnv} {
			if _, ok := env[k]; ok {
				t.Errorf("inherited %s", k)
			}
		}
		expected := map[string]string{"HOME": r.NextHome(), "ANDROID_AVD_HOME": r.AvdHome(), "ANDROID_ADB_SERVER_PORT": fmt.Sprint(port),
			"ANDROID_SDK_ROOT": r.RuntimeSDK(), "TMPDIR": r.NextTemp() + "/", "ADB_USB": "0", "ADB_MDNS": "0", "ADB_LOCAL_TRANSPORT_MAX_PORT": "5554",
			"ANDROID_EMU_ENABLE_CRASH_REPORTING": "0", "LANG": "en_US.UTF-8"}
		for k, v := range expected {
			if env[k] != v {
				t.Errorf("wrong %s", k)
			}
		}
	}
	bad, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(bad.Dir, "runtime")); err != nil {
		t.Fatal(err)
	}
	if err := bad.PrepareNextHome(); err == nil {
		t.Error("followed a link")
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
		t.Error("mutated target")
	}
	if err := os.Chmod(r.NextHome(), 0755); err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareNextHome(); err == nil {
		t.Error("shared Android home")
	}
}

func TestNextLeaseBindsDirectoryIdentity(t *testing.T) {
	for _, name := range []string{"avd", "program", "tools", "sdk"} {
		t.Run(name, func(t *testing.T) {
			r := leaseFixture(t)
			l, err := r.NewNextLease(0)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.WriteNextLease(l); err != nil {
				t.Fatal(err)
			}
			dir := map[string]string{"avd": l.AVD, "program": l.Program, "tools": r.CoreDir(), "sdk": l.SDK}[name]
			if err := os.Rename(dir, dir+".previous"); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{dir, r.CoreDir(), l.Program} {
				if err := os.MkdirAll(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := r.ReadNextLease(0); err == nil {
				t.Fatal("rebound by path alone")
			}
			if err := r.WriteNextLease(l); err == nil {
				t.Fatal("stale callback overwrote the reservation")
			}
		})
	}
}

func TestNextLeaseBindsWorkspaceAndGeneration(t *testing.T) {
	r := leaseFixture(t)
	payload := t.TempDir()
	for _, name := range []string{"emulator", NextEngineDir} {
		if err := os.Rename(filepath.Join(r.SDK(), name), filepath.Join(payload, name)); err != nil {
			t.Fatal(err)
		}
	}
	bind := func(workspace, id string) *Root {
		t.Helper()
		bound, err := r.WithProgram(workspace, strings.Repeat(id, 64), payload)
		if err != nil {
			t.Fatal(err)
		}
		return bound
	}
	bound := bind("work", "a")
	l, err := bound.NewNextLease(0)
	if err != nil {
		t.Fatal(err)
	}
	if err = bound.WriteNextLease(l); err != nil {
		t.Fatal(err)
	}
	for _, other := range []*Root{bind("work", "b"), bind("other", "a"), r} {
		if _, err := other.ReadNextLease(0); err == nil {
			t.Fatal("accepted another binding")
		}
	}
	if got, err := bound.ReadNextLease(0); err != nil || got != l {
		t.Fatal("lost the original binding")
	}
}
