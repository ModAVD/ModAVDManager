//go:build windows

package components

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func verificationArchive(t *testing.T) (root.SDKComponent, []byte) {
	t.Helper()
	c := root.NextSystemImageComponent()
	zip := makeZip(t,
		zentry{"x86_64/system.img", "system image"},
		zentry{"x86_64/vendor.img", "vendor"},
		zentry{"x86_64/kernel-ranchu", "kernel"},
		zentry{"x86_64/ramdisk.img", "ramdisk"},
		zentry{"x86_64/source.properties", "Pkg.Revision=7\n"},
	)
	c.Size, c.SHA1, c.SHA256 = int64(len(zip)), sum1(zip), sum256(string(zip))
	c.KeyHashes = map[string]string{"kernel-ranchu": sum256("kernel"), "ramdisk.img": sum256("ramdisk")}
	c.UnpackedHashes = map[string]string{
		"system.img": sum256("system image"), "vendor.img": sum256("vendor"),
		"kernel-ranchu": sum256("kernel"), "ramdisk.img": sum256("ramdisk"),
		"source.properties": sum256("Pkg.Revision=7\n"),
	}
	return c, zip
}

func writeVerificationFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
}

// Uses production Fetch and real checksum verification of local archives.
// Cancellation at the verification event must not turn into a cache-removal error.
func TestNextArchiveVerificationCancel(t *testing.T) {
	for _, variant := range []string{"cached", "fresh", "complete-part", "verified", "wrong-size", "control"} {
		t.Run(variant, func(t *testing.T) {
			c, zip := verificationArchive(t)
			setup(t, c)
			m := newMirror(t, map[string][]byte{path.Base(c.URL): zip})
			r := tempRoot(t)
			putNextEngine(t, r, "ok")
			final := filepath.Join(downloadsDir(r), c.ZipName)
			if variant == "complete-part" {
				writeVerificationFile(t, final+".part", zip)
			} else if variant == "wrong-size" {
				writeVerificationFile(t, final, []byte("partial owned cache"))
			} else if variant != "fresh" {
				writeVerificationFile(t, final, zip)
			}
			cache := filepath.Join(r.GuestPatchDir(), "system-img-data-none.img")
			writeVerificationFile(t, cache, []byte("old owned fixture cache"))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			canceledAtVerification := false
			o := opts(m)
			o.KeepDownloads = true
			o.Log = logx.New(func(_ logx.Level, msg string) {
				if ((variant == "cached" || variant == "wrong-size") && strings.Contains(msg, "校验中")) ||
					(variant == "fresh" && strings.Contains(msg, "校验 SHA-1")) ||
					(variant == "complete-part" && strings.HasPrefix(msg, "—") && strings.Contains(msg, c.FetchName)) ||
					(variant == "verified" && strings.Contains(msg, "校验通过，直接用")) {
					canceledAtVerification = true
					cancel()
				}
			})
			_, err := Fetch(ctx, r, o)
			installed := c.Complete(c.Dir(r.SDK()))
			archiveRetained := exists(final) || exists(final+".part")
			cachePreserved := exists(cache)
			t.Logf("canceled=%v code=%v installed=%v archiveRetained=%v cachePreserved=%v zipRequests=%d error=%v",
				canceledAtVerification, errs.CodeOf(err), installed, archiveRetained, cachePreserved, len(m.zipReqs()), err)
			if variant == "control" {
				if err != nil || !installed || cachePreserved || len(m.zipReqs()) != 0 {
					t.Fatalf("valid cached control failed: %v", err)
				}
				return
			}
			if !canceledAtVerification {
				t.Fatal("verification callback not reached")
			}
			if errs.CodeOf(err) != errs.Canceled || installed || !archiveRetained || !cachePreserved {
				t.Fatalf("canceled verification changed state or returned the wrong code: %v", err)
			}
			wantRequests := 0
			if variant == "fresh" {
				wantRequests = 1
			}
			if len(m.zipReqs()) != wantRequests {
				t.Fatal("unexpected additional download")
			}
			if variant == "wrong-size" {
				return
			}
			again := opts(m)
			again.KeepDownloads = true
			if _, err := Fetch(context.Background(), r, again); err != nil || !c.Complete(c.Dir(r.SDK())) ||
				len(m.zipReqs()) != wantRequests || exists(cache) {
				t.Fatalf("retry did not reuse valid archive and install normally: %v requests=%d", err, len(m.zipReqs()))
			}
		})
	}
}

func TestNextArchiveVerificationStillRejectsWrongHashes(t *testing.T) {
	for _, digest := range []string{"sha1", "sha256"} {
		t.Run(digest, func(t *testing.T) {
			c, zip := verificationArchive(t)
			if digest == "sha1" {
				c.SHA1 = strings.Repeat("0", 40)
			} else {
				c.SHA256 = strings.Repeat("0", 64)
			}
			setup(t, c)
			m := newMirror(t, map[string][]byte{path.Base(c.URL): zip})
			r := tempRoot(t)
			putNextEngine(t, r, "ok")
			_, err := Fetch(context.Background(), r, opts(m))
			if errs.CodeOf(err) != errs.ComponentsRejected || exists(c.Dir(r.SDK())) || len(m.zipReqs()) != 1 {
				t.Fatalf("wrong %s should be rejected: %v requests=%d", digest, err, len(m.zipReqs()))
			}
		})
	}
}

func lockVerificationFileForRead(t *testing.T, path string) windows.Handle {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestNextArchiveVerificationPreservesRealIOFailures(t *testing.T) {
	for _, variant := range []string{"reading-part", "invalidating-cache"} {
		t.Run(variant, func(t *testing.T) {
			c, zip := verificationArchive(t)
			setup(t, c)
			m := newMirror(t, map[string][]byte{path.Base(c.URL): zip})
			r := tempRoot(t)
			putNextEngine(t, r, "ok")
			final := filepath.Join(downloadsDir(r), c.ZipName)
			heldPath := final + ".part"
			if variant == "invalidating-cache" {
				writeVerificationFile(t, final, zip)
				heldPath = filepath.Join(r.GuestPatchDir(), "system-img-data-none.img")
				writeVerificationFile(t, heldPath, []byte("old owned fixture cache"))
			} else {
				writeVerificationFile(t, heldPath, zip)
			}
			held := lockVerificationFileForRead(t, heldPath)
			_, err := Fetch(context.Background(), r, opts(m))
			if closeErr := windows.CloseHandle(held); closeErr != nil {
				t.Fatal(closeErr)
			}
			t.Logf("real sharing violation code=%v error=%v retained=%v", errs.CodeOf(err), err, exists(heldPath))
			if errs.CodeOf(err) != errs.Internal || !exists(heldPath) || exists(c.Dir(r.SDK())) || len(m.zipReqs()) != 0 {
				t.Fatalf("real I/O failure did not preserve its error and data: %v", err)
			}
		})
	}
}

func TestPlaintextInvalidationCancelWhileWaiting(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(r.GuestPatchDir(), "system-img-data-none.img")
	writeVerificationFile(t, cache, []byte("existing owned fixture cache"))
	held, ok, err := host.TryLock(filepath.Join(r.GuestPatchDir(), ".system-img-data-encryption.lock"))
	if err != nil || !ok {
		t.Fatalf("lock setup: %v %v", ok, err)
	}
	defer held.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- invalidatePlaintextSystemImageCache(ctx, r) }()
	select {
	case err := <-done:
		t.Fatalf("invalidation did not wait for lifecycle lock: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	cancel()
	before := time.Now()
	select {
	case err := <-done:
		preserved := exists(cache)
		t.Logf("cancellation returned before lock release in %v: %v cachePreserved=%v", time.Since(before), err, preserved)
		if !errors.Is(err, context.Canceled) || !preserved {
			t.Fatalf("canceled invalidation changed cache: %v preserved=%v", err, preserved)
		}
	case <-time.After(time.Second):
		// Release our fixture lock before failing, so the old waiter can exit.
		held.Unlock()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
		t.Fatal("canceled invalidation waited for the generation lock to be released")
	}
	if l, ok, err := host.TryLock(filepath.Join(r.GuestPatchDir(), ".system-img-data-encryption.lock")); err != nil || ok {
		if ok {
			l.Unlock()
		}
		t.Fatalf("canceled waiter changed the generation holder: ok=%v err=%v", ok, err)
	}
}

func TestNextArchiveCancelDuringPlaintextLock(t *testing.T) {
	c, zip := verificationArchive(t)
	setup(t, c)
	m := newMirror(t, map[string][]byte{path.Base(c.URL): zip})
	r := tempRoot(t)
	putNextEngine(t, r, "ok")
	final := filepath.Join(downloadsDir(r), c.ZipName)
	writeVerificationFile(t, final, zip)
	cache := filepath.Join(r.GuestPatchDir(), "system-img-data-none.img")
	writeVerificationFile(t, cache, []byte("owned old cache"))
	heldPath := filepath.Join(r.GuestPatchDir(), ".system-img-data-encryption.lock")
	held, ok, e := host.TryLock(heldPath)
	if e != nil || !ok {
		t.Fatalf("generation lock ok=%v err=%v", ok, e)
	}
	defer held.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	verified := make(chan struct{})
	var once sync.Once
	o := opts(m)
	o.KeepDownloads = true
	o.Log = logx.New(func(_ logx.Level, msg string) {
		if strings.Contains(msg, "校验通过，直接用") {
			once.Do(func() { close(verified) })
		}
	})
	done := make(chan error, 1)
	go func() { _, e := Fetch(ctx, r, o); done <- e }()
	select {
	case <-verified:
	case e := <-done:
		t.Fatalf("fetch failed before archive validation: %v", e)
	case <-time.After(4 * time.Second):
		t.Fatal("owned archive not validated")
	}
	select {
	case e := <-done:
		t.Fatalf("fetch did not wait on held generation lock: %v", e)
	case <-time.After(200 * time.Millisecond):
	}
	before := time.Now()
	cancel()
	select {
	case e := <-done:
		t.Logf("Fetch canceled before generation lock release: elapsed=%v code=%v", time.Since(before), errs.CodeOf(e))
		if errs.CodeOf(e) != errs.Canceled {
			t.Fatalf("cancel code=%v err=%v", errs.CodeOf(e), e)
		}
	case <-time.After(900 * time.Millisecond):
		held.Unlock()
		select {
		case e := <-done:
			t.Fatalf("Fetch canceled only after releasing generation lock: elapsed>900ms code=%v err=%v", errs.CodeOf(e), e)
		case <-time.After(3 * time.Second):
			t.Fatal("fetch did not return even after own lock release")
		}
	}
	second, ok, e := host.TryLock(heldPath)
	if ok {
		second.Unlock()
	}
	if e != nil || ok {
		t.Fatalf("existing generation holder changed: ok=%v err=%v", ok, e)
	}
	cached, e := os.ReadFile(cache)
	if e != nil || string(cached) != "owned old cache" {
		t.Fatalf("canceled fetch changed image cache: %v", e)
	}
	bytes, e := os.ReadFile(final)
	if e != nil || string(bytes) != string(zip) || c.Complete(c.Dir(r.SDK())) || len(m.zipReqs()) != 0 {
		t.Fatalf("canceled fetch changed archive, installed image or redownloaded: err=%v installed=%v requests=%d", e, c.Complete(c.Dir(r.SDK())), len(m.zipReqs()))
	}
	held.Unlock()
	again := opts(m)
	again.KeepDownloads = true
	if _, e := Fetch(context.Background(), r, again); e != nil || !c.Complete(c.Dir(r.SDK())) || exists(cache) || len(m.zipReqs()) != 0 {
		t.Fatalf("retry failed to reuse verified archive normally: %v requests=%d", e, len(m.zipReqs()))
	}
	t.Log("existing holder preserved, verified archive reused without GET, retry installed and invalidated cache normally")
}

func TestPlaintextCacheLockBusyTimeout(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(r.GuestPatchDir(), "system-img-data-none.img")
	writeVerificationFile(t, cache, []byte("owned cache"))
	path := filepath.Join(r.GuestPatchDir(), ".system-img-data-encryption.lock")
	held, ok, err := host.TryLock(path)
	if err != nil || !ok {
		t.Fatalf("lock setup: ok=%v err=%v", ok, err)
	}
	defer held.Unlock()
	const timeout = 180 * time.Millisecond
	before := time.Now()
	l, err := waitPlaintextCacheLock(context.Background(), path, timeout)
	elapsed := time.Since(before)
	if l != nil {
		l.Unlock()
	}
	if l != nil || errs.CodeOf(err) != errs.Busy || !strings.Contains(err.Error(), "等待明文 system.img 缓存锁超时") ||
		elapsed < timeout-20*time.Millisecond || elapsed > timeout+2*time.Second || !exists(cache) {
		t.Fatalf("expected same busy timeout without deleting cache: elapsed=%v err=%v", elapsed, err)
	}
	if second, ok, e := host.TryLock(path); e != nil || ok {
		if ok {
			second.Unlock()
		}
		t.Fatalf("timed-out waiter changed the existing generation holder: ok=%v err=%v", ok, e)
	}
	t.Logf("real held lock timed out as busy at %v, cache intact", elapsed)
	held.Unlock()
	l, err = waitPlaintextCacheLock(context.Background(), path, timeout)
	if err != nil || l == nil {
		t.Fatalf("lock reacquisition failed: %v", err)
	}
	l.Unlock()
}
