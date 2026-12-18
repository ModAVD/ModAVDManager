package report

import (
	"os"
	"strings"
	"testing"

	"modavd/internal/buildinfo"
	"modavd/internal/root"
)

func TestProblemPackManagerAndInstalledPackageVersion(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	check := func(pkg string) {
		t.Helper()
		got := packageVersionLines(r)
		if len(got) != 2 || !strings.HasPrefix(got[0], "管理器："+buildinfo.Version+"（") || got[1] != pkg {
			t.Fatalf("versions: %q, want %q and %q", got, buildinfo.Version, pkg)
		}
	}
	check("整包：读不到版本")
	if err := os.WriteFile(r.ManifestPath(), []byte(`{"version":"0.54.1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	check("整包：0.54.1")
}
