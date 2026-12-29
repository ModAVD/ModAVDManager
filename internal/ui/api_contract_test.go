package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"modavd/internal/buildinfo"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

var (
	routeRE  = regexp.MustCompile(`HandleFunc\("([A-Z]+ /api/[^"]+)"`)
	listedRE = regexp.MustCompile("`([A-Z]+ /api/[^`]+)`")
)

// TestAPIDocClassifiesEveryRoute: each endpoint the server registers is in exactly one of the four tables of API.md
// and API.en.md, in the same table in both, and the tables name no endpoint that does not exist.
func TestAPIDocClassifiesEveryRoute(t *testing.T) {
	src, err := os.ReadFile("http.go")
	if err != nil {
		t.Fatal(err)
	}
	var routes []string
	for _, m := range routeRE.FindAllStringSubmatch(string(src), -1) {
		routes = append(routes, m[1])
	}
	slices.Sort(routes)
	if len(routes) == 0 {
		t.Fatal("no routes found in http.go")
	}

	var first [][]string
	for _, doc := range []struct {
		file, end string
		tiers     []string
	}{
		{"API.md", "\n## 连接与安全\n", []string{"\n### 核心\n", "\n### 可选\n", "\n### 实验\n", "\n### 内部\n"}},
		{"API.en.md", "\n## Connection and security\n", []string{"\n### Core\n", "\n### Optional\n", "\n### Experimental\n", "\n### Internal\n"}},
	} {
		data, err := os.ReadFile(doc.file)
		if err != nil {
			t.Fatal(err)
		}
		rest, _, ok := strings.Cut(strings.ReplaceAll(string(data), "\r\n", "\n"), doc.end)
		if !ok {
			t.Fatalf("%s: no heading %q", doc.file, strings.TrimSpace(doc.end))
		}
		tiers := make([][]string, len(doc.tiers))
		var all []string
		for k := len(doc.tiers) - 1; k >= 0; k-- {
			before, table, ok := strings.Cut(rest, doc.tiers[k])
			if !ok {
				t.Fatalf("%s: no heading %q", doc.file, strings.TrimSpace(doc.tiers[k]))
			}
			for _, m := range listedRE.FindAllStringSubmatch(table, -1) {
				tiers[k] = append(tiers[k], m[1])
			}
			all = append(all, tiers[k]...)
			rest = before
		}
		slices.Sort(all)
		if !slices.Equal(all, routes) {
			t.Errorf("%s: the tables under the version section must list every endpoint of http.go once\nmissing: %q\nextra or repeated: %q",
				doc.file, without(routes, all), without(all, routes))
		}
		if first == nil {
			first = tiers
			continue
		}
		for k := range tiers {
			if !slices.Equal(tiers[k], first[k]) {
				t.Errorf("%s: %s differs from API.md", doc.file, strings.TrimSpace(doc.tiers[k]))
			}
		}
	}
}

// TestAPIDocListsThePhonePort: the section about phone access names every endpoint of the phone port, and no other.
func TestAPIDocListsThePhonePort(t *testing.T) {
	src, err := os.ReadFile("../phone/routes.go")
	if err != nil {
		t.Fatal(err)
	}
	var routes []string
	for _, m := range regexp.MustCompile(`HandleFunc\("([A-Z]+ /[^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		routes = append(routes, strings.TrimSuffix(m[1], "{$}"))
	}
	slices.Sort(routes)
	if len(routes) < 10 {
		t.Fatalf("%q", routes)
	}
	for file, heads := range map[string][2]string{"API.md": {"\n### 手机访问 ", "\n### 按应用走代理 "}, "API.en.md": {"\n### Phone access ", "\n### Per-app proxy "}} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		_, section, _ := strings.Cut(strings.ReplaceAll(string(data), "\r\n", "\n"), heads[0])
		section, _, _ = strings.Cut(section, heads[1])
		var listed []string
		for _, m := range regexp.MustCompile("`(GET /|GET /p/<[^`]*|[A-Z]+ /r/[^`]*)`").FindAllStringSubmatch(section, -1) {
			route, _, _ := strings.Cut(m[1], "?")
			route, _, _ = strings.Cut(route, "<")
			listed = append(listed, route)
		}
		slices.Sort(listed)
		if listed = slices.Compact(listed); !slices.Equal(listed, routes) {
			t.Errorf("%s: %q\nroutes.go: %q", file, listed, routes)
		}
	}
}

// without returns the elements of a left after taking each element of b out once.
func without(a, b []string) []string {
	left := slices.Clone(a)
	for _, s := range b {
		if k := slices.Index(left, s); k >= 0 {
			left = slices.Delete(left, k, k+1)
		}
	}
	return left
}

func TestInfoReportsAPIVersion(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	(&server{root: r, mgr: &gameStartBackend{}}).handleInfo(w, httptest.NewRequest(http.MethodGet, "/api/info", nil))
	var info struct {
		Protocol   int `json:"protocol"`
		APIVersion int `json:"api_version"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil || w.Code != http.StatusOK {
		t.Fatalf("GET /api/info: %d %s (%v)", w.Code, w.Body, err)
	}
	if info.APIVersion != buildinfo.HTTPAPIVersion || info.Protocol != buildinfo.Protocol {
		t.Fatalf("info = %+v", info)
	}
}
