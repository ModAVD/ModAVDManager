package emu

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/emu/ksu"
	"modavd/internal/guestpatch"
	"modavd/internal/kernelsu"
	"modavd/internal/root"
)

func nextBridgeFixtureBytes(name string) []byte { return []byte("fixture " + name) }

func fixtureNextBridgeProfile() kernelsu.Profile {
	var p kernelsu.Profile
	for _, name := range []string{nextShimName, nextGateName} {
		data := nextBridgeFixtureBytes(name)
		p.Files = append(p.Files, kernelsu.File{Name: name, Size: int64(len(data)), SHA256: guestpatch.SHA256Hex(data)})
	}
	return p
}

func writeBridgeComponentFixture(t *testing.T, r *root.Root, install bool) {
	t.Helper()
	p := fixtureNextBridgeProfile()
	dir := filepath.Join("sdk", "emulator", root.NextEngineDir, "bridge-next")
	files := map[string]root.ComponentManifestFile{}
	// A similarly named classic shim is intentionally present under a different package path.
	files["sdk/emulator/resources/modavd/"+nextShimName] = root.ComponentManifestFile{
		Size: 1, SHA256: guestpatch.SHA256Hex([]byte("C")),
	}
	for _, f := range p.Files {
		files[filepath.ToSlash(filepath.Join(dir, f.Name))] = root.ComponentManifestFile{Size: f.Size, SHA256: f.SHA256}
		if install {
			putNextBridgeFixture(t, r.EngineEmulatorDir(), filepath.Join("bridge-next", f.Name), nextBridgeFixtureBytes(f.Name))
		}
	}
	// Lower-case keys are the on-disk contract, not Go field names.
	metadata := make(map[string]any)
	for name, f := range files {
		metadata[name] = map[string]any{"size": f.Size, "sha256": f.SHA256}
	}
	raw, err := json.Marshal(map[string]any{"components": map[string]any{"bridge": map[string]any{"version": "1.0.0", "files": metadata}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.ManifestPath(), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestNextBridgeProfileFromManifest(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	if _, err := ksu.NextBridgeProfile(r); err == nil {
		t.Fatal("missing component manifest accepted")
	}
	writeBridgeComponentFixture(t, r, true)
	m := &Manager{Root: r}
	if b, err := m.nextBridgePair(); err != nil || b == nil || !b.valid() {
		t.Fatalf("valid package was refused: %v", err)
	}
	dir := filepath.Join(r.EngineEmulatorDir(), "bridge-next")
	data := nextBridgeFixtureBytes(nextGateName)
	data[0] ^= 1
	putNextBridgeFixture(t, dir, nextGateName, data)
	if b, err := m.nextBridgePair(); b != nil || err == nil {
		t.Fatal("same-size altered library was accepted")
	}
	putNextBridgeFixture(t, dir, nextGateName, nextBridgeFixtureBytes(nextGateName))
	if err := os.WriteFile(r.ManifestPath(), []byte(`{"components":{"bridge":{"version":"1.0.0","files":{"sdk/emulator/resources/modavd/libmodavd_bridge.so":{"size":1,"sha256":"`+
		guestpatch.SHA256Hex([]byte("C"))+`"}}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := m.nextBridgePair(); b != nil || err == nil || m.nextBridgeID() != "" || m.nextListsProbe() != "" {
		t.Fatal("Classic declaration admitted a Next pair or generated a probe")
	}
}
