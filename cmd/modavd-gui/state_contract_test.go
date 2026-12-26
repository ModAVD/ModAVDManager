package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"modavd/internal/root"
	"modavd/internal/testutil"
	"modavd/internal/ui"
)

// TestStateFileKeepsItsFormat: a third-party front end finds the running manager through this file, by scanning the
// folder for the one that names its root (internal/ui/API.md, "第三方界面怎么连接"). Its place, name and fields are part of
// what api_version promises.
func TestStateFileKeepsItsFormat(t *testing.T) {
	home := testutil.TempDir(t)
	for _, name := range []string{"LOCALAPPDATA", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(name, home)
	}
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if dir := ui.AppDataDir(); filepath.Base(dir) != "ModAVD" || !strings.HasPrefix(dir, home) {
		t.Fatalf("state files go to %s", dir)
	}
	files := func() []string {
		found, err := filepath.Glob(filepath.Join(ui.AppDataDir(), "ui-*.json"))
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	read := func() map[string]any {
		t.Helper()
		found := files()
		if len(found) != 1 || !regexp.MustCompile(`^ui-[0-9a-f]{16}\.json$`).MatchString(filepath.Base(found[0])) {
			t.Fatalf("state files: %q", found)
		}
		data, err := os.ReadFile(found[0])
		if err != nil {
			t.Fatal(err)
		}
		var st map[string]any
		if err := json.Unmarshal(data, &st); err != nil {
			t.Fatal(err)
		}
		return st
	}

	in, err := lockInstance(r)
	if err != nil || in == nil {
		t.Fatalf("lock: %v %v", in, err)
	}
	defer in.release()
	if err := in.writeState("http://127.0.0.1:51234/", "first"); err != nil {
		t.Fatal(err)
	}
	st := read()
	started, _ := st["started_at"].(string)
	delete(st, "started_at")
	want := map[string]any{"pid": float64(os.Getpid()), "url": "http://127.0.0.1:51234/", "port": float64(51234), "token": "first", "root": r.Dir}
	if !reflect.DeepEqual(st, want) || started == "" {
		t.Fatalf("state %v (started_at %q), want %v", st, started, want)
	}

	// an update ends this manager and starts the next one: no file in between, then a new address and token
	in.release()
	if left := files(); len(left) != 0 {
		t.Fatalf("left after the manager ended: %q", left)
	}
	next, err := lockInstance(r)
	if err != nil || next == nil {
		t.Fatalf("lock: %v %v", next, err)
	}
	defer next.release()
	if err := next.writeState("http://127.0.0.1:51235/", "second"); err != nil {
		t.Fatal(err)
	}
	if st := read(); st["url"] != "http://127.0.0.1:51235/" || st["token"] != "second" {
		t.Fatalf("state of the next manager: %v", st)
	}

	want["started_at"] = started
	for file, heads := range map[string]string{"API.md": "\n## 第三方界面怎么连接\n", "API.en.md": "\n## Connecting a third-party front end\n"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "internal", "ui", file))
		if err != nil {
			t.Fatal(err)
		}
		_, section, ok := strings.Cut(strings.ReplaceAll(string(data), "\r\n", "\n"), heads)
		section, _, _ = strings.Cut(section, "\n## ")
		if !ok {
			t.Fatalf("%s: no heading %q", file, strings.TrimSpace(heads))
		}
		for field := range want {
			if !strings.Contains(section, `"`+field+`"`) {
				t.Errorf("%s does not show the field %s", file, field)
			}
		}
	}
}
