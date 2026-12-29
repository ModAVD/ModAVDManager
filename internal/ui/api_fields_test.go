package ui

import (
	"encoding"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"modavd/internal/buildinfo"
	"modavd/internal/components"
	"modavd/internal/emu"
	"modavd/internal/gamesource"
	"modavd/internal/usage"
)

var updateAPI = flag.Bool("update", false, "add the API's new fields to testdata/api-v<N>.txt")

// apiTypes are the bodies the core and optional endpoints answer with and the results of their jobs, by the name the
// list of fields gives them. A type named here is written once; the others are spelled out where they are used.
var apiTypes = []struct {
	name string
	v    any
}{
	{"Info", infoView{}},
	{"RootInfo", emu.RootInfo{}},
	{"EngineOption", emu.EngineOption{}},
	{"Error", errorBody{}},
	{"Job", jobView{}},
	{"JobList", jobList{}},
	{"InstanceInfo", emu.InstanceInfo{}},
	{"InstanceList", instanceList{}},
	{"UpdateResult", emu.UpdateResult{}},
	{"DeleteResult", emu.DeleteResult{}},
	{"ForgetStorageResult", forgetStorageResult{}},
	{"CloneResult", emu.CloneResult{}},
	{"StartResult", emu.StartResult{}},
	{"StopResult", emu.StopResult{}},
	{"InstallResult", emu.InstallResult{}},
	{"LaunchResult", emu.LaunchResult{}},
	{"AppList", appList{}},
	{"PackageList", packageList{}},
	{"DiskDetailsResult", emu.DiskDetailsResult{}},
	{"DiskCompactResult", emu.DiskCompactResult{}},
	{"DiskReclaimResult", emu.DiskReclaimResult{}},
	{"CheckResult", emu.CheckResult{}},
	{"UsageResult", usage.Result{}},
	{"ComponentsResult", DiagComponentsResult{}},
	{"LicenseResult", DiagLicenseResult{}},
	{"FetchResult", DiagFetchResult{}},
	{"ComponentSource", componentSourceView{}},

	{"DeviceOptions", emu.DeviceOptions{}},
	{"HostGPUList", HostGPUList{}},
	{"ProxyView", proxyView{}},
	{"ProxyMark", proxyMark{}},
	{"ProxySuggestion", emu.AppProxySuggestion{}},
	{"ProxyProbe", emu.AppProxyProbe{}},
	{"GamePlayer", gamesource.Player{}},
	{"ImportApp", emu.ImportApp{}},
	{"ResourceEntry", emu.ResourceEntry{}},
	{"ImportEstimate", emu.ImportEstimate{}},
	{"GameImportResult", emu.GameImportResult{}},
	{"PlayStoreStatus", components.PlayStoreStatus{}},
	{"PlayStoreResult", emu.PlayStoreResult{}},
	{"AppRootStatus", emu.AppRootStatus{}},
	{"CollectResult", DiagCollectResult{}},
	{"UpdateView", updateView{}},
	{"Locale", localeView{}},
	{"Theme", themeView{}},
	{"BootCount", bootCountView{}},
}

// apiEvents are the events whose format is promised, with what each carries.
var apiEvents = []struct {
	name string
	v    any
}{
	{"instances", instanceList{}},
	{"job", jobView{}},
	{"update", updateView{}},
	{"proxy", proxyMarkList{}},
	{"apps", appsChanged{}},
	{"log", logEvent{}},
	{"ping", struct{}{}},
}

// apiKinds are the kinds of job that the core and optional endpoints start.
var apiKinds = []string{kindStart, kindStop, kindCreate, kindClone, kindInstall, kindLaunch, kindComponents, kindCollect,
	kindDiskCompact, kindDiskReclaim, kindGameImport, kindAppRoot, kindPlayStoreInstall, kindPlayStoreUninstall,
	kindPlayStoreImport, kindBridgeRestore, kindUpdate}

// TestAPIKeepsItsFields holds the promise of API.md ("版本和承诺") for what the API answers: within one api_version no
// field, event, state or job kind goes away or changes its type. testdata/api-v<N>.txt is the list; new lines are
// added with -update, and a line is only ever taken out by hand.
func TestAPIKeepsItsFields(t *testing.T) {
	file := fmt.Sprintf("testdata/api-v%d.txt", buildinfo.HTTPAPIVersion)
	now := apiContract()
	data, err := os.ReadFile(file)
	if err != nil && !(*updateAPI && os.IsNotExist(err)) {
		t.Fatal(err)
	}
	var kept []string
	for line := range strings.Lines(strings.ReplaceAll(string(data), "\r\n", "\n")) {
		if line = strings.TrimSpace(line); line != "" {
			kept = append(kept, line)
		}
	}
	if gone := without(kept, now); len(gone) > 0 {
		t.Errorf("front ends written for api_version %d rely on these, and the manager no longer sends them this way:\n  %s\n"+
			"Keep them, or raise buildinfo.HTTPAPIVersion. Only what API.md calls experimental may be taken out of %s by hand.",
			buildinfo.HTTPAPIVersion, strings.Join(gone, "\n  "), file)
	}
	added := without(now, kept)
	if len(added) == 0 {
		return
	}
	if !*updateAPI {
		t.Errorf("new in the API:\n  %s\nDescribe them in API.md and API.en.md, then run: go test ./internal/ui -run TestAPIKeepsItsFields -update",
			strings.Join(added, "\n  "))
		return
	}
	all := append(kept, added...)
	slices.Sort(all)
	if err := os.MkdirAll("testdata", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(strings.Join(all, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// apiContract is one line per field ("Job.progress.done number"), event, state and kind, sorted.
func apiContract() []string {
	d := describer{names: map[reflect.Type]string{}}
	for _, x := range apiTypes {
		d.names[reflect.TypeOf(x.v)] = x.name
	}
	for _, x := range apiTypes {
		d.fields(x.name+".", reflect.TypeOf(x.v))
	}
	for _, x := range apiEvents {
		d.add("event "+x.name, d.kind("event "+x.name, reflect.TypeOf(x.v)))
	}
	for _, kind := range apiKinds {
		d.lines = append(d.lines, "Job.kind = "+kind)
	}
	for _, state := range []string{stateRunning, stateDone, stateFailed, stateCanceled} {
		d.lines = append(d.lines, "Job.state = "+state)
	}
	for _, status := range []emu.Status{emu.StatusOffline, emu.StatusStarting, emu.StatusOnline, emu.StatusCreating, emu.StatusCreateFailed} {
		d.lines = append(d.lines, "InstanceInfo.status = "+string(status))
	}
	slices.Sort(d.lines)
	return d.lines
}

// describer writes down how encoding/json renders a type: "?" after a field that can be missing, "|null" after a type
// that can be null.
type describer struct {
	names map[reflect.Type]string
	open  []reflect.Type // the unnamed structs being spelled out, against a type that contains itself
	lines []string
}

func (d *describer) add(path, kind string) { d.lines = append(d.lines, path+" "+kind) }

func (d *describer) fields(prefix string, t reflect.Type) {
	seen := map[string]bool{}
	var walk func(reflect.Type)
	walk = func(t reflect.Type) {
		var embedded []reflect.Type
		for f := range t.Fields() {
			name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "-" && opts == "" {
				continue
			}
			if f.Anonymous && name == "" {
				e := f.Type
				if e.Kind() == reflect.Pointer {
					e = e.Elem()
				}
				if e.Kind() == reflect.Struct {
					embedded = append(embedded, e)
					continue
				}
			}
			if !f.IsExported() {
				continue
			}
			if name == "" {
				name = f.Name
			}
			if seen[name] {
				continue // an outer field of the same name wins
			}
			seen[name] = true
			kind := d.kind(prefix+name, f.Type)
			o := strings.Split(opts, ",")
			if slices.Contains(o, "string") {
				kind = "string"
			}
			if slices.Contains(o, "omitempty") || slices.Contains(o, "omitzero") {
				name, kind = name+"?", strings.TrimSuffix(kind, "|null")
			}
			d.add(prefix+name, kind)
		}
		for _, e := range embedded {
			walk(e)
		}
	}
	walk(t)
}

var (
	jsonMarshaler = reflect.TypeFor[json.Marshaler]()
	textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
)

func (d *describer) kind(path string, t reflect.Type) string {
	if t.Kind() == reflect.Pointer {
		return d.kind(path, t.Elem()) + "|null"
	}
	if name := d.names[t]; name != "" {
		return name
	}
	switch {
	case t.Implements(jsonMarshaler) || reflect.PointerTo(t).Implements(jsonMarshaler):
		return "custom"
	case t.Implements(textMarshaler):
		return "string"
	}
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "bool"
	case reflect.Interface:
		return "any"
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return "string"
		}
		return "[" + d.kind(path+"[]", t.Elem()) + "]"
	case reflect.Map:
		return "{" + d.kind(path+"{}", t.Elem()) + "}"
	case reflect.Struct:
		if slices.Contains(d.open, t) {
			return "object"
		}
		d.open = append(d.open, t)
		d.fields(path+".", t)
		d.open = d.open[:len(d.open)-1]
		return "object"
	}
	return "number"
}

// TestAPIDocNamesEveryEvent: the event stream's section names each event the server sends, and no other.
func TestAPIDocNamesEveryEvent(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	sent := []string{}
	sendRE := regexp.MustCompile(`(?:hub\.send|hub\.broadcast|\bwrite)\("([a-z]+)"`)
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range sendRE.FindAllStringSubmatch(string(src), -1) {
			sent = append(sent, m[1])
		}
	}
	slices.Sort(sent)
	sent = slices.Compact(sent)
	for _, x := range apiEvents {
		if !slices.Contains(sent, x.name) {
			t.Errorf("no %s event is sent any more", x.name)
		}
	}
	for file, heads := range map[string][2]string{
		"API.md":    {"\n### 事件流 ", "\n### "},
		"API.en.md": {"\n### Event stream ", "\n### "},
	} {
		var listed []string
		for _, m := range regexp.MustCompile(`(?m)^event: ([a-z]+)$`).FindAllStringSubmatch(docSection(t, file, heads[0], heads[1]), -1) {
			listed = append(listed, m[1])
		}
		slices.Sort(listed)
		if !slices.Equal(listed, sent) {
			t.Errorf("%s lists the events %q, the server sends %q", file, listed, sent)
		}
	}
}

// TestAPIDocStatusCodes: the table of error codes says the HTTP status the server really answers with, and a code with a
// status of its own is not left out.
func TestAPIDocStatusCodes(t *testing.T) {
	src, err := os.ReadFile("../errs/errs.go")
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, m := range regexp.MustCompile(`(?m)^\t[A-Z]\w+ += "([a-z_]+)"`).FindAllStringSubmatch(string(src), -1) {
		codes = append(codes, m[1])
	}
	if len(codes) < 15 {
		t.Fatalf("codes: %q", codes)
	}
	row := regexp.MustCompile("(?m)^\\| (.*`[a-z_]+`.*) \\| (\\d{3}) \\|$")
	for file, heads := range map[string][2]string{"API.md": {"\n## 错误\n", "\n## "}, "API.en.md": {"\n## Errors\n", "\n## "}} {
		listed := map[string]int{}
		for _, m := range row.FindAllStringSubmatch(docSection(t, file, heads[0], heads[1]), -1) {
			status, _ := strconv.Atoi(m[2])
			for _, c := range regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(m[1], -1) {
				listed[c[1]] = status
			}
		}
		// the two the server answers before any endpoint runs (ServeHTTP)
		for code, status := range map[string]int{"unauthorized": http.StatusUnauthorized, "forbidden": http.StatusForbidden} {
			if listed[code] != status {
				t.Errorf("%s: %s is listed with %d, want %d", file, code, listed[code], status)
			}
			delete(listed, code)
		}
		for _, code := range codes {
			want := httpStatus(code)
			if got, ok := listed[code]; ok && got != want || !ok && want != http.StatusInternalServerError {
				t.Errorf("%s: %s is listed with %d, the server answers %d", file, code, got, want)
			}
			delete(listed, code)
		}
		if len(listed) > 0 {
			t.Errorf("%s lists codes that do not exist: %v", file, listed)
		}
	}
}

// docSection is the text of file from the heading that starts with head up to the next line that starts with end.
func docSection(t *testing.T, file, head, end string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(strings.ReplaceAll(string(data), "\r\n", "\n"), head)
	if !ok {
		t.Fatalf("%s: no heading %q", file, strings.TrimSpace(head))
	}
	section, _, _ = strings.Cut(section, end)
	return section
}
