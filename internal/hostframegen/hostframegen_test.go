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
	want := append(append([]string{}, stripped...), envPrefix+"=1", envPrefix+"_FSR=1", envPrefix+"_MULTIPLIER=2")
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
	want := []string{"OTHER=1", "MODAVD_HOST_FRAME_GENERATION=1", "MODAVD_HOST_FRAME_GENERATION_FSR=1", "MODAVD_HOST_FRAME_GENERATION_MULTIPLIER=2"}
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

func TestXeSSCapability(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "fishtank.exe")
	b := []byte("fixture")
	for _, p := range []string{exe, filepath.Join(dir, xessFG), filepath.Join(dir, xessLL)} {
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := fmt.Sprintf(`{"schema":1,"feature":"host-frame-generation","backend":"xess3","sha256":"%x","xess_fg_sha256":"%x","xess_ll_sha256":"%x"}`, sha256.Sum256(b), sha256.Sum256(b), sha256.Sum256(b))
	if err := os.WriteFile(filepath.Join(dir, MarkerName), []byte(m), 0600); err != nil {
		t.Fatal(err)
	}
	want := []string{"MODAVD_HOST_FRAME_GENERATION=1", "MODAVD_HOST_FRAME_GENERATION_XESS=1", "MODAVD_HOST_FRAME_GENERATION_MULTIPLIER=2"}
	if got := WindowEnvironment(nil, true, true, exe); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if err := os.Remove(filepath.Join(dir, xessLL)); err != nil {
		t.Fatal(err)
	}
	if Verify(exe) || Available(exe) {
		t.Fatal("missing XeLL accepted")
	}
}

func TestDualHostFrameGenerationCapability(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "fishtank.exe")
	bytes := []byte("fixture")
	for _, p := range []string{exe, filepath.Join(dir, fsrLoader), filepath.Join(dir, fsrFrameGeneration), filepath.Join(dir, xessFG), filepath.Join(dir, xessLL)} {
		if err := os.WriteFile(p, bytes, 0600); err != nil {
			t.Fatal(err)
		}
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(bytes))
	marker := fmt.Sprintf(`{"schema":1,"feature":"host-frame-generation","backend":"dual","sha256":"%s","fsr_loader_sha256":"%s","fsr_framegeneration_sha256":"%s","xess_fg_sha256":"%s","xess_ll_sha256":"%s"}`, digest, digest, digest, digest, digest)
	if err := os.WriteFile(filepath.Join(dir, MarkerName), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	if got := Backends(exe); !reflect.DeepEqual(got, []string{FSR, XeSS}) {
		t.Fatalf("backends %v", got)
	}
	for _, b := range []string{FSR, XeSS, Off} {
		var want []string
		want = []string{"KEEP=1"}
		if b == FSR {
			want = append(want, envPrefix+"=1", envPrefix+"_FSR=1", envPrefix+"_MULTIPLIER=2")
		}
		if b == XeSS {
			want = append(want, envPrefix+"=1", envPrefix+"_XESS=1", envPrefix+"_MULTIPLIER=2")
		}
		base := []string{"KEEP=1", envPrefix + "_FSR=0", envPrefix + "_XESS=1"}
		if got := WindowEnvironmentFor(base, b, true, exe); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s env %v", b, got)
		}
	}
	meta := jsonord.NewObject().Obj()
	if Resolve(meta, Backends(exe)) != Off {
		t.Fatal("default not off")
	}
	meta.Set(MetaKey, jsonord.NewBool(true))
	if Resolve(meta, Backends(exe)) != FSR {
		t.Fatal("legacy default not fsr")
	}
	meta.Set(BackendMetaKey, jsonord.NewString(XeSS))
	if Resolve(meta, Backends(exe)) != XeSS {
		t.Fatal("explicit preference missing")
	}
	if err := os.Remove(filepath.Join(dir, xessLL)); err != nil {
		t.Fatal(err)
	}
	if got := Backends(exe); !reflect.DeepEqual(got, []string{FSR}) {
		t.Fatalf("degraded marker %v", got)
	}
	if got := WindowEnvironmentFor(nil, XeSS, true, exe); len(got) != 0 {
		t.Fatalf("unexpected fallback %v", got)
	}
}
