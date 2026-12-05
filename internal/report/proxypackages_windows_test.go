//go:build windows

package report

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/appproxy"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// TestCollectDropsProxyPackages: instances.<i>.appProxyPackages (the apps installed in the guest) is in neither
// the full report nor a scoped one; the other keys, appProxy included, stay.
func TestCollectDropsProxyPackages(t *testing.T) {
	for _, tc := range []struct {
		name string
		ids  []int
	}{{"full", nil}, {"scoped", []int{1}}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "full", testTempDir(t), "")
			guardDials(t, f.adbPort)
			meta := filepath.Join(f.root, root.MetadataFile)
			b, err := os.ReadFile(meta)
			if err != nil {
				t.Fatal(err)
			}
			v, err := jsonord.Parse(b)
			if err != nil {
				t.Fatal(err)
			}
			const marker = "com.example.secret-app"
			setting := jsonord.NewObject()
			setting.Obj().Set("enabled", jsonord.NewBool(true))
			pkgs, err := jsonord.Parse([]byte(`[{"package":"` + marker + `","name":"Secret","uid":10123,"system":false}]`))
			if err != nil {
				t.Fatal(err)
			}
			inst := v.Obj().Get("instances").Obj().Get("1").Obj()
			inst.Set(appproxy.MetaKey, setting)
			inst.Set(appproxy.PackagesMetaKey, pkgs)
			if err := os.WriteFile(meta, v.MarshalPython(), 0o644); err != nil {
				t.Fatal(err)
			}
			res, err := collect(context.Background(), f.root, f.host, CollectOptions{
				Instances: tc.ids, OutDir: filepath.Join(f.base, "out"), StageDir: filepath.Join(f.base, "stage"), NoExplorer: true,
				now: func() time.Time { return f.now }, getenv: f.getenv, pid: 4321,
			})
			if err != nil {
				t.Fatal(err)
			}
			_, files := readZip(t, res.ZipPath)
			out, ok := files[root.MetadataFile]
			if !ok {
				t.Fatal("no mas-avd.json in the archive")
			}
			if s := string(out); strings.Contains(s, appproxy.PackagesMetaKey) || strings.Contains(s, marker) {
				t.Errorf("the archive's mas-avd.json has the app list:\n%s", s)
			}
			got, err := jsonord.Parse(out)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Obj().Get("instances").Obj().Get("1").Obj().Has(appproxy.MetaKey) || !got.Obj().Get("instances").Obj().Get("1").Obj().Has("memoryMb") {
				t.Errorf("other keys of instance 1 are gone:\n%s", out)
			}
		})
	}
}

// A mas-avd.json that does not parse is copied as it is in a full report (it was before).
func TestCopyMetadataBadFile(t *testing.T) {
	dir := testTempDir(t)
	src, dst := filepath.Join(dir, "src.json"), filepath.Join(dir, "dst.json")
	const bad = `{"instances": {"1": {"appProxyPackages": [`
	if err := os.WriteFile(src, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := copyMetadata(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != bad {
		t.Errorf("got %q", b)
	}
}
