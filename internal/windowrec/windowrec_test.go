package windowrec

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
)

func testRoot(t *testing.T) *root.Root {
	t.Helper()
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func writeRecord(t *testing.T, r *root.Root, i int, rec Record) {
	t.Helper()
	if err := os.MkdirAll(r.AvdHome(), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(r, i), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRead(t *testing.T) {
	r := testRoot(t)
	if _, ok := Read(r, 1); ok {
		t.Fatal("a missing record was read")
	}
	writeRecord(t, r, 1, Record{PID: 10, Created: 20, Engine: string(engine.Next)})
	rec, ok := Read(r, 1)
	if !ok || rec.PID != 10 || rec.Created != 20 {
		t.Fatalf("record = %+v %v", rec, ok)
	}
	for _, tt := range []struct {
		name string
		data string
		ok   bool
	}{
		{"no pid", `{"created":20}`, false},
		{"malformed", `{`, false},
		{"not an object", `[]`, false},
		{"too large", `{"pid":10,"pad":"` + strings.Repeat("x", 1024) + `"}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(Path(r, 1), []byte(tt.data), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, ok := Read(r, 1); ok != tt.ok {
				t.Fatalf("read = %v, want %v", ok, tt.ok)
			}
		})
	}
}

func TestSamePath(t *testing.T) {
	dir := t.TempDir()
	one := filepath.Join(dir, "one.exe")
	two := filepath.Join(dir, "two.exe")
	for _, path := range []string{one, two} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if root.CurrentPlatform().Linux() {
		other := filepath.Join(dir, "ONE.exe")
		if err := os.WriteFile(other, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if SamePath(one, other) {
			t.Error("accepted a different Linux executable that differs only by case")
		}
	} else if !SamePath(one, strings.ToUpper(one)) {
		t.Error("the same path in another case is not the same")
	}
	if same, known := SamePathKnown(one, two); same || !known {
		t.Errorf("two existing files: same=%v known=%v", same, known)
	}
	if same, known := SamePathKnown(one, filepath.Join(dir, "missing.exe")); same || known {
		t.Errorf("a missing file: same=%v known=%v", same, known)
	}
	if SamePath("", one) {
		t.Error("an empty path is the same as a file")
	}
}

func TestCheck(t *testing.T) {
	r := testRoot(t)
	const index = 1
	other := filepath.Join(t.TempDir(), ProgramName)
	for _, path := range []string{other, Exe(r)} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := host.Process{PID: 10, Created: 20, Name: ProgramName}
	rec := Record{PID: p.PID, Created: p.Created, Engine: string(engine.Next)}
	exe := Exe(r)
	queries := func(image func(host.Process) (string, error), command func(host.Process) ([]string, error)) Queries {
		return Queries{Image: image, Command: command}
	}
	goodImage := func(host.Process) (string, error) { return exe, nil }
	goodCommand := func(host.Process) ([]string, error) {
		return []string{ProgramName, "@" + root.AvdName(index), "-fishtank", "5554"}, nil
	}
	for _, tt := range []struct {
		name string
		rec  Record
		ok   bool
		p    host.Process
		q    Queries
		args func([]string) bool
		want Verdict
	}{
		{"match", rec, true, p, queries(goodImage, goodCommand), nil, Match},
		{"no record", rec, false, p, queries(goodImage, goodCommand), nil, NoMatch},
		{"another engine", Record{PID: p.PID, Created: p.Created, Engine: string(engine.Classic)}, true, p, queries(goodImage, goodCommand), nil, NoMatch},
		{"another process", rec, true, host.Process{PID: 11, Created: 21}, queries(goodImage, goodCommand), nil, NoMatch},
		{"PID reused", rec, true, host.Process{PID: p.PID, Created: 21}, queries(goodImage, goodCommand), nil, NoMatch},
		{"no creation time in the record", Record{PID: p.PID, Engine: string(engine.Next)}, true, p, queries(goodImage, goodCommand), nil, Uncertain},
		{"no creation time of the process", rec, true, host.Process{PID: p.PID}, queries(goodImage, goodCommand), nil, Uncertain},
		{"unreadable image", rec, true, p, queries(func(host.Process) (string, error) { return "", errors.New("no") }, goodCommand), nil, Uncertain},
		{"another installation's image", rec, true, p, queries(func(host.Process) (string, error) { return other, nil }, goodCommand), nil, NoMatch},
		{"image that cannot be identified", rec, true, p, queries(func(host.Process) (string, error) {
			return filepath.Join(t.TempDir(), ProgramName), nil
		}, goodCommand), nil, Uncertain},
		{"unreadable command line", rec, true, p, queries(goodImage, func(host.Process) ([]string, error) { return nil, errors.New("no") }), nil, Uncertain},
		{"another instance", rec, true, p, queries(goodImage, func(host.Process) ([]string, error) {
			return []string{ProgramName, "@mas_2"}, nil
		}), nil, NoMatch},
		{"extra check fails", rec, true, p, queries(goodImage, goodCommand), func([]string) bool { return false }, NoMatch},
		{"extra check passes", rec, true, p, queries(goodImage, goodCommand), func([]string) bool { return true }, Match},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := Check(r, index, tt.rec, tt.ok, tt.p, tt.q, tt.args); got != tt.want {
				t.Fatalf("check = %v, want %v", got, tt.want)
			}
		})
	}
}
