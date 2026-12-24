//go:build darwin && cgo

package adb

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/root"
)

func TestNextMacRegistration(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := instanceDir(r, 0)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	good := "avd.dir=" + dir + "\navd.id=mas_0\nport.serial=20000\nport.adb=20001\ngrpc.port=20002\n"
	if actual, ok := macRegistration([]byte(good+"avd.name=Custom title\n"), r, 0); !ok || actual.Console != 20000 || actual.AvdDir != dir {
		t.Fatal(actual, ok)
	}
	for name, bad := range map[string]string{
		"foreign":        strings.Replace(good, dir, t.TempDir(), 1),
		"other instance": strings.Replace(good, "avd.id=mas_0", "avd.id=mas_1", 1),

		"wrong adb":       strings.Replace(good, "20001", "5037", 1),
		"wrong console":   strings.Replace(good, "20000", "21300", 1),
		"no grpc":         strings.Replace(good, "grpc.port=20002", "", 1),
		"unreadable grpc": strings.Replace(good, "20002", "bad", 1),
		"duplicate":       good + "  PORT.SERIAL = 20000\n",
		"conflicting":     good + "avd.dir=elsewhere\n",
		"empty":           "",
	} {
		if _, ok := macRegistration([]byte(bad), r, 0); ok {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestNextMacEnvironmentProof(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareNextHome(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{r.AvdHome(), r.RuntimeSDK()} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{}
	for _, entry := range r.NextEnvironment(nil, r.AdbServerPort()) {
		k, v, _ := strings.Cut(entry, "=")
		env[k] = v
	}
	if !matchesNextEnvironment(r, env, true) || !matchesPlatformServer(r, r.AdbServerPort(), env) ||
		matchesPlatformServer(r, r.ScriptAdbServerPort(), env) || matchesPlatformServer(r, 5037, env) {
		t.Fatal("bad server routing")
	}
	for _, key := range []string{"ANDROID_AVD_HOME", "ANDROID_USER_HOME", "ANDROID_SDK_ROOT", "ADB_LOCAL_TRANSPORT_MAX_PORT", "ADB_USB", "ADB_MDNS", "ADB_MDNS_AUTO_CONNECT"} {
		delete(env, key)
	}
	if matchesNextEnvironment(r, env, true) || !matchesNextEnvironment(r, env, false) {
		t.Fatal("launcher and child evidence conflated")
	}
	for _, key := range []string{"HOME", "TMPDIR", "ANDROID_ADB_SERVER_PORT", "ANDROID_EMU_ENABLE_CRASH_REPORTING"} {
		old := env[key]
		delete(env, key)
		if matchesNextEnvironment(r, env, false) {
			t.Errorf("accepted child missing %s", key)
		}
		env[key] = old
	}
}

func TestMacNextKeyPermissions(t *testing.T) {
	file := filepath.Join(t.TempDir(), "testkey")
	if err := os.WriteFile(file, []byte("test input"), 0600); err != nil {
		t.Fatal(err)
	}
	if !validKey(file, true) {
		t.Fatal("rejected private file")
	}
	if err := os.Symlink(file, file+".link"); err != nil {
		t.Fatal(err)
	}
	if validKey(file+".link", true) {
		t.Fatal("accepted symlink")
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if validKey(file, true) {
		t.Fatal("accepted shared file")
	}
	if err := os.Link(file, file+".second"); err != nil {
		t.Fatal(err)
	}
	if validKey(file, false) {
		t.Fatal("accepted hard link")
	}
}

func TestMacRegistrationBlocksReuse(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !NextRegistrationClear(r, 0) {
		t.Fatal("empty root")
	}
	base := NextDiscoveryDir(r)
	for _, dir := range []string{base, instanceDir(r, 0), instanceDir(r, 1)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	record := "avd.dir=" + instanceDir(r, 1) + "\navd.id=mas_1\navd.name=NextTest\nport.serial=20010\nport.adb=20011\ngrpc.port=20012\n"
	path := filepath.Join(base, "pid_999.ini")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(record)
	if !NextRegistrationClear(r, 0) || NextRegistrationClear(r, 1) || !noOtherRegistration(r, 1, filepath.Base(path)) {
		t.Fatal("failed to distinguish two indices in one workspace")
	}
	for _, broken := range []string{"", "unknown", strings.Replace(record, "20011", "20001", 1),
		strings.Replace(record, "mas_1", "mas_0", 1), record + "port.serial=20000\n"} {
		write(broken)
		if NextRegistrationClear(r, 0) || NextRegistrationClear(r, 1) {
			t.Fatal("registration conflict treated as free")
		}
	}
	write(record)
	if err := os.Symlink(path, filepath.Join(base, "pid_880.ini")); err != nil {
		t.Fatal(err)
	}
	if NextRegistrationClear(r, 0) || noOtherRegistration(r, 1, filepath.Base(path)) {
		t.Fatal("ignored an unreadable record")
	}
}

func TestNextBootReady(t *testing.T) {
	const id = "0023bfed-4357-4ef2-9bad-99f255c3074f"
	const ok = "1\npackage:/system/framework/framework-res.apk\n" + id
	if !nextBootReady(ok, id) || !nextBootReady(strings.ReplaceAll(ok, "\n", "\r\n"), id) {
		t.Fatal("guest and package manager both ready")
	}
	for _, got := range []string{"", "1\n" + id, "1\npackage:\n" + id, "1\nError: service not found\n" + id,
		"0" + ok[1:], ok + "d", ok + "\nmore"} {
		if nextBootReady(got, id) {
			t.Errorf("accepted %q", got)
		}
	}
}
