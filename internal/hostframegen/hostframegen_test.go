package hostframegen

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"modavd/internal/jsonord"
)

func TestCapabilityAndWindowEnvironment(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "fishtank.exe")
	binary := []byte("synthetic exact window build")
	if err := os.WriteFile(exe, binary, 0600); err != nil {
		t.Fatal(err)
	}
	meta := jsonord.NewObject().Obj()
	if Enabled(nil) || Enabled(meta) {
		t.Fatal("default enabled")
	}
	meta.Set(MetaKey, jsonord.NewBool(true))
	if !Enabled(meta) {
		t.Fatal("preference not persisted")
	}
	base := []string{"PATH=original", "modavd_host_frame_generation=1", "MODAVD_HOST_FRAME_GENERATION_NVIDIA=1", "MODAVD_HOST_FRAME_GENERATION_SYNC_PAINT=1", "Other=value"}
	stripped := []string{"PATH=original", "Other=value"}
	if Verify(exe) || Available(exe) {
		t.Fatal("missing marker accepted")
	}
	if got := WindowEnvironment(base, true, true, exe); !reflect.DeepEqual(got, stripped) {
		t.Fatalf("missing marker environment %v", got)
	}
	runtimeBytes := []byte("synthetic FSR runtime")
	for _, name := range []string{fsrLoader, fsrFrameGeneration} {
		if err := os.WriteFile(filepath.Join(dir, name), runtimeBytes, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeMarker := func(digest [32]byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, MarkerName), []byte(fmt.Sprintf(`{"schema":1,"feature":"host-frame-generation","sha256":"%x","backend":"fsr3.1.6","fsr_loader_sha256":"%x","fsr_framegeneration_sha256":"%x"}`, digest, sha256.Sum256(runtimeBytes), sha256.Sum256(runtimeBytes))), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeMarker(sha256.Sum256([]byte("wrong binary")))
	if Verify(exe) || Available(exe) {
		t.Fatal("wrong checksum accepted")
	}
	writeMarker(sha256.Sum256(binary))
	if !Verify(exe) || !Available(exe) {
		t.Fatal("matching capability refused")
	}
	want := append(append([]string{}, stripped...), envPrefix+"=1", envPrefix+"_FSR=1")
	if got := WindowEnvironment(base, Enabled(meta), true, exe); !reflect.DeepEqual(got, want) {
		t.Fatalf("enabled env %v", got)
	}
	for _, on := range []struct{ enabled, windows bool }{{false, true}, {true, false}} {
		if got := WindowEnvironment(base, on.enabled, on.windows, exe); !reflect.DeepEqual(got, stripped) {
			t.Fatalf("wrong platform or disabled %v", got)
		}
	}
	if err := os.WriteFile(exe, append(binary, '!'), 0600); err != nil {
		t.Fatal(err)
	}
	if Verify(exe) || Available(exe) {
		t.Fatal("replacement reused old marker")
	}
	if got := WindowEnvironment(base, true, true, exe); !reflect.DeepEqual(got, stripped) {
		t.Fatalf("changed binary accepted %v", got)
	}
	if base[1] != "modavd_host_frame_generation=1" {
		t.Fatal("input environment was mutated")
	}
}

func TestFSRCapabilityRequiresExactRuntime(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "fishtank.exe")
	files := map[string][]byte{exe: []byte("fixture window"), filepath.Join(dir, fsrLoader): []byte("fixture loader"), filepath.Join(dir, fsrFrameGeneration): []byte("fixture framegen")}
	for path, data := range files {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeMarker := func(backend string) {
		t.Helper()
		b := fmt.Sprintf(`{"schema":1,"feature":"host-frame-generation","sha256":"%x","backend":"%s","fsr_loader_sha256":"%x","fsr_framegeneration_sha256":"%x"}`, sha256.Sum256(files[exe]), backend, sha256.Sum256(files[filepath.Join(dir, fsrLoader)]), sha256.Sum256(files[filepath.Join(dir, fsrFrameGeneration)]))
		if err := os.WriteFile(filepath.Join(dir, MarkerName), []byte(b), 0600); err != nil {
			t.Fatal(err)
		}
	}
	base := []string{"OTHER=1", "MODAVD_HOST_FRAME_GENERATION_NVIDIA=1", "modavd_host_frame_generation_fsr=0", "MODAVD_HOST_FRAME_GENERATION_TRACE_FRAMES=1"}
	writeMarker("")
	if Verify(exe) || Available(exe) {
		t.Fatal("legacy backend accepted")
	}
	writeMarker("unknown")
	if Verify(exe) || Available(exe) {
		t.Fatal("unknown backend accepted")
	}
	writeMarker(fsrBackend)
	if !Verify(exe) || !Available(exe) {
		t.Fatal("exact FSR files refused")
	}
	want := []string{"OTHER=1", "MODAVD_HOST_FRAME_GENERATION=1", "MODAVD_HOST_FRAME_GENERATION_FSR=1"}
	if got := WindowEnvironment(base, true, true, exe); !reflect.DeepEqual(got, want) {
		t.Fatalf("wrong FSR env %v", got)
	}
	if err := os.Remove(filepath.Join(dir, fsrFrameGeneration)); err != nil {
		t.Fatal(err)
	}
	if Verify(exe) || Available(exe) {
		t.Fatal("missing FSR DLL accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, fsrFrameGeneration), []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if Verify(exe) || Available(exe) {
		t.Fatal("modified FSR DLL accepted")
	}
	if got := WindowEnvironment(base, true, true, exe); !reflect.DeepEqual(got, []string{"OTHER=1"}) {
		t.Fatalf("unexpected fallback env %v", got)
	}
}
