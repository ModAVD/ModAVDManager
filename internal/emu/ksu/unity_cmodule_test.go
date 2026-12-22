package ksu

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
)

func TestUnityDeveloperOptions(t *testing.T) {
	dir := t.TempDir()
	py := filepath.Join(dir, "python")
	if err := os.WriteFile(py, []byte("fixture only"), 0600); err != nil {
		t.Fatal(err)
	}
	o := UnitySessionOptions{Python: py, LoaderDir: dir, NativeLibrary: filepath.Join(dir, "native.so"), FridaServer: filepath.Join(dir, "server"), Package: "org.test.owned", APKSHA: strings.Repeat("a", 64), BoundaryModule: "libruntimeqa.so", BoundarySymbol: "qa_frame_boundary", FPS: 240, Seconds: 20, AuthorizedApp: true}
	if err := o.validate(); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*UnitySessionOptions){
		func(x *UnitySessionOptions) { x.AuthorizedApp = false },
		func(x *UnitySessionOptions) { x.Package = "org.test;other" },
		func(x *UnitySessionOptions) { x.APKSHA = strings.Repeat("A", 64) },
		func(x *UnitySessionOptions) { x.FPS = 60 },
		func(x *UnitySessionOptions) { x.Seconds = 61 },
		func(x *UnitySessionOptions) { x.BoundaryModule = "../bad.so" },
		func(x *UnitySessionOptions) { x.BoundarySymbol = "a;b" },
		func(x *UnitySessionOptions) { x.ExperimentalAsync = true },
		func(x *UnitySessionOptions) { x.Python = "relative" },
	} {
		bad := o
		mutate(&bad)
		if bad.validate() == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	async := o
	async.ExperimentalAsync = true
	async.BoundaryModule = ""
	async.BoundarySymbol = ""
	async.Activity = "org.test.owned.FrameActivity"
	if err := async.validate(); err != nil {
		t.Fatal(err)
	}
	async.Seconds = 31
	if async.validate() == nil {
		t.Fatal("unbounded async accepted")
	}
	async.Seconds = 20
	async.Activity = ""
	if async.validate() == nil {
		t.Fatal("no foreground activity accepted")
	}
}

func TestUnityPinnedCopy(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "fixture")
	dst := filepath.Join(dir, "output")
	data := []byte("verified fixture")
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	pin := fmt.Sprintf("%x", sha256.Sum256(data))
	if err := copyUnityPinned(src, dst, pin, int64(len(data)), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if got, e := os.ReadFile(dst); e != nil || string(got) != string(data) {
		t.Fatal(got, e)
	}
	if copyUnityPinned(src, filepath.Join(dir, "wrong"), strings.Repeat("0", 64), 1, 100) == nil {
		t.Fatal("wrong hash accepted")
	}
	if copyUnityPinned(src, filepath.Join(dir, "oversized"), pin, 1, 2) == nil {
		t.Fatal("oversized accepted")
	}
	if copyUnityPinned(src, dst, pin, 1, 100) == nil {
		t.Fatal("overwriting stage accepted")
	}
}

func TestUnityReceipts(t *testing.T) {
	probe := "{\"probe\":{\"mapped\":true,\"disposed\":true},\"pid\":\"1234\"}\n"
	apply := "{\"applied\":{\"code\":0,\"before\":60,\"after\":240},\"pid\":\"1234\"}\n"
	restore := "{\"restored\":{\"code\":0,\"before\":240,\"after\":60,\"disposed\":true},\"pid\":\"1234\"}\n"
	got, e := parseUnitySession(probe+apply+restore, 8, 240)
	if e != nil || got.PID != "1234" || got.Restored.After != 60 {
		t.Fatal(got, e)
	}
	preserved := "{\"restored\":{\"code\":2,\"before\":120,\"after\":120,\"disposed\":true},\"pid\":\"1234\"}\n"
	if _, e := parseUnitySession(probe+apply+preserved, 8, 240); e != nil {
		t.Fatal(e)
	}
	unchanged := "{\"applied\":{\"code\":1,\"before\":240,\"after\":240},\"pid\":\"1234\"}\n"
	disposed := "{\"restored\":{\"code\":1,\"before\":0,\"after\":0,\"disposed\":true},\"pid\":\"1234\"}\n"
	if _, e := parseUnitySession(probe+strings.ReplaceAll(unchanged, "240", "300")+disposed, 8, 240); e != nil {
		t.Fatal("existing higher app target should remain unchanged", e)
	}
	if _, e := parseUnitySession(probe+unchanged+disposed, 8, 240); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{apply + restore, probe + apply, probe + apply + strings.Replace(restore, "1234", "1235", 1), probe + apply + strings.Replace(restore, "\"disposed\":true", "\"disposed\":false", 1), probe + apply + strings.Replace(restore, "\"after\":60", "\"after\":99", 1), probe + apply + strings.Replace(preserved, "120", "240", -1), probe + apply + restore + restore, probe + strings.Replace(apply, "240", "200", 1) + restore, probe + strings.Replace(apply, "\"code\":0,", "", 1) + restore, probe + apply + strings.Replace(restore, "\"before\":240,", "", 1), probe + apply + restore + "{truncated"} {
		if _, e := parseUnitySession(bad, 8, 240); e == nil {
			t.Fatalf("accepted bad receipt: %s", bad)
		}
	}
}

func TestUnityTransportOwnership(t *testing.T) {
	ctx := context.Background()
	serial := "emulator-20080"
	d := unityDevice{serial: serial, remote: "/data/local/tmp/modavd-unity-test"}
	forward := serial + " tcp:27100 tcp:27042\n"
	d.run = func(_ context.Context, _ time.Duration, args ...string) adb.Result {
		return adb.Result{Code: 0, Out: forward}
	}
	if ok, e := d.forwardMatches(ctx, 27100); !ok || e != nil {
		t.Fatal(ok, e)
	}
	forward = "emulator-20000 tcp:27100 tcp:27042"
	if _, e := d.forwardMatches(ctx, 27100); e == nil {
		t.Fatal("foreign forward accepted")
	}
	forward = serial + " tcp:27100 tcp:27042\n" + serial + " tcp:27100 tcp:27042"
	if _, e := d.forwardMatches(ctx, 27100); e == nil {
		t.Fatal("duplicate forward accepted")
	}
	listener := "LISTEN 0 10 127.0.0.1:27042 0.0.0.0:* users:((\"frida-server\",pid=1234,fd=7))"
	d.shell = func(_ context.Context, _ string, _ time.Duration) adb.Result {
		return adb.Result{Code: 0, Out: listener}
	}
	if pid, e := d.listener(ctx); pid != "1234" || e != nil {
		t.Fatal(pid, e)
	}
	listener = strings.Replace(listener, "127.0.0.1:27042", "0.0.0.0:27042", 1)
	if _, e := d.listener(ctx); e == nil {
		t.Fatal("public listener accepted")
	}
	listener = d.remote + "/frida-server\n" + unityFridaServerSHA + "  /proc/1234/exe"
	if !d.ownedPID(ctx, "1234") {
		t.Fatal("exact owned process rejected")
	}
	if d.ownedPID(ctx, "+1234") || d.ownedPID(ctx, "1") {
		t.Fatal("bad pid accepted")
	}
	listener = "/another/path\n" + unityFridaServerSHA + "  /proc/1234/exe"
	if d.ownedPID(ctx, "1234") {
		t.Fatal("foreign process accepted")
	}
}
