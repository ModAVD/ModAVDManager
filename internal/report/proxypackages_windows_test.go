//go:build windows

package report

import (
	"context"
	"errors"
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

// A mas-avd.json whose app lists cannot be taken out (it does not parse, or they sit where dropProxyPackages
// does not look) is not copied at all; one without app lists is copied as it is, even when it does not parse.
func TestCopyMetadataBadFile(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		withheld   bool
	}{
		{"broken with lists", `{"instances": {"1": {"appProxyPackages": [{"package":"com.example.secret-app"`, true},
		{"lists elsewhere", `{"instances": [{"appProxyPackages": [{"package":"com.example.secret-app"}]}]}`, true},
		{"broken without lists", `{"instances": {"1": {"memoryMb": 4096`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := testTempDir(t)
			src, dst := filepath.Join(dir, "src.json"), filepath.Join(dir, "dst.json")
			if err := os.WriteFile(src, []byte(tc.text), 0o644); err != nil {
				t.Fatal(err)
			}
			err := copyMetadata(src, dst)
			b, readErr := os.ReadFile(dst)
			if tc.withheld {
				if !errors.Is(err, errMetadataWithheld) {
					t.Errorf("err = %v, want errMetadataWithheld", err)
				}
				if readErr == nil {
					t.Errorf("dst was written: %q", b)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tc.text {
				t.Errorf("got %q", b)
			}
		})
	}
}

// TestCollectWithholdsBrokenMetadata: a full report of a root whose mas-avd.json has app lists but does not
// parse has no mas-avd.json and nothing of the lists anywhere in the ZIP, and says why in its log.
func TestCollectWithholdsBrokenMetadata(t *testing.T) {
	f := newFixture(t, "full", testTempDir(t), "")
	guardDials(t, f.adbPort)
	meta := filepath.Join(f.root, root.MetadataFile)
	b, err := os.ReadFile(meta)
	if err != nil {
		t.Fatal(err)
	}
	const marker = "com.example.secret-app"
	broken := strings.Replace(string(b), `"instances"`, `"appProxyPackages": [{"package": "`+marker+`"}], "instances"`, 1)
	broken = strings.TrimRight(broken, " \r\n")
	broken = broken[:len(broken)-1] // cut the closing brace: it no longer parses
	if err := os.WriteFile(meta, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := collect(context.Background(), f.root, f.host, CollectOptions{
		OutDir: filepath.Join(f.base, "out"), StageDir: filepath.Join(f.base, "stage"), NoExplorer: true,
		now: func() time.Time { return f.now }, getenv: f.getenv, pid: 4321,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, files := readZip(t, res.ZipPath)
	if _, ok := files[root.MetadataFile]; ok {
		t.Error("the archive has mas-avd.json")
	}
	said := false
	for name, data := range files {
		if strings.Contains(string(data), marker) {
			t.Errorf("%s in the archive has the app list", name)
		}
		said = said || strings.Contains(string(data), "未附 mas-avd.json")
	}
	if !said {
		t.Error("nothing in the archive says mas-avd.json was left out")
	}
}
