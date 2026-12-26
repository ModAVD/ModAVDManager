package bridge

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

func TestBridgeBackingProof(t *testing.T) {
	target := filepath.Join(t.TempDir(), "vendor.img")
	const original = "raw original"
	if err := os.WriteFile(target, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	base, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	disk := Disk{Overlay: "vendor.img.qcow2", Old: "original/vendor.img", Target: target, VirtualSize: int64(len(original)), Stale: true}
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(original)))
	proof := Proof{Path: disk.Old, Size: disk.VirtualSize, SHA256: sum}
	for _, source := range []struct {
		p  Proof
		ok bool
	}{
		{proof, true}, {Proof{Path: target, Previous: disk.Old, Size: proof.Size, SHA256: sum}, true},
		{Proof{}, false}, {Proof{Path: target, Size: proof.Size, SHA256: sum}, false},
		{Proof{Path: disk.Old, Size: proof.Size, SHA256: "broken"}, false},
	} {
		if got := source.p.MatchesSource(disk.Old); got != source.ok {
			t.Fatalf("MatchesSource(%+v) = %v", source.p, got)
		}
	}
	next, err := disk.Verify(t.Context(), base, proof)
	if err != nil || next.Path != target || next.Previous != disk.Old || next.SHA256 != sum {
		t.Fatalf("moved: %+v, %v", next, err)
	}
	// Even if the ID, change stamp, path and size look current (interrupted repair),
	// a stale header always needs a byte-for-byte content hash of the candidate.
	proof = next
	proof.SHA256 = strings.Repeat("a", 64)
	if _, err = base.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	_, err = disk.Verify(t.Context(), base, proof)
	if errs.CodeOf(err) != errs.PrecheckFailed || strings.Contains(err.Error(), "SHA-256") || !strings.Contains(errs.OutputOf(err), "SHA-256") {
		t.Fatalf("same-size substitute: %v", err)
	}
	disk.VirtualSize++
	if _, err = disk.Verify(t.Context(), base, next); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("virtual size: %v", err)
	}
	disk.VirtualSize--
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = disk.Verify(ctx, base, next); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("canceled verification: %v", err)
	}
}

func TestBridgeBackingsWithoutMarker(t *testing.T) {
	dir := t.TempDir()
	// The stock boot does not use the offline bridge disks or their record.
	if err := os.WriteFile(filepath.Join(dir, BackingFile), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := BackingService{Root: r}
	in := &avd.Instance{Dir: dir}
	if err := m.Prepare(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, contract.WritableSystemMarker), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Prepare(t.Context(), in); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("corrupt record: %v", err)
	}
}

func TestBridgeBackingEnrollmentAndChangedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "system.img")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	disk := Disk{Old: path, Target: path, Overlay: path + ".qcow2"}
	verify := func(proof Proof) (Proof, error) {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		return disk.Verify(t.Context(), f, proof)
	}
	proof, err := verify(Proof{})
	if err != nil || proof.Path != path || proof.Size != 8 || proof.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte("original"))) {
		t.Fatalf("before first boot: %+v %v", proof, err)
	}
	disk.VirtualSize = 8
	if got, err := verify(proof); err != nil || got != proof {
		t.Fatalf("existing disk: %+v %v", got, err)
	}
	replacement := path + ".new"
	if err := os.WriteFile(replacement, []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	if _, err := verify(proof); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("different file at recorded path: %v", err)
	}
}

func TestBridgeBaseReadProtectsAgainstWriters(t *testing.T) {
	if !root.CurrentPlatform().Windows() {
		t.Skip("Windows file sharing")
	}
	path := filepath.Join(t.TempDir(), "raw")
	if err := os.WriteFile(path, []byte("raw"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := host.OpenStableRead(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.WriteFile(path, []byte("bad"), 0600); err == nil {
		t.Fatal("could write a base being verified")
	}
	if err := os.Rename(path, path+".moved"); err == nil {
		t.Fatal("could replace a base being verified")
	}
}
