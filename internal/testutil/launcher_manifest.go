package testutil

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

const LauncherFixtureVersion = "1.3.0"
const LauncherFixtureCode = 4

// WriteLauncherFixture adds the launcher metadata to a disposable root while
// preserving unrelated manifest fields (such as the test's package version).
func WriteLauncherFixture(t testing.TB, dir string, data []byte) string {
	t.Helper()
	rel := fmt.Sprintf("components/com.modavd.applist_%d.apk", LauncherFixtureCode)
	file := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "modavd-manifest.json")
	raw, err := os.ReadFile(name)
	var v struct {
		Components map[string]any `json:"components"`
	}
	obj := make(map[string]json.RawMessage)
	if err == nil {
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if v.Components == nil {
		v.Components = make(map[string]any)
	}
	v.Components["launcher"] = map[string]any{"version": LauncherFixtureVersion, "version_code": LauncherFixtureCode,
		"files": map[string]any{rel: map[string]any{"size": len(data), "sha256": fmt.Sprintf("%x", sha256.Sum256(data))}}}
	obj["components"], err = json.Marshal(v.Components)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}
