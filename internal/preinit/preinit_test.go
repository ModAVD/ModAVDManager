//go:build !windows

package preinit

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

// guest is the part of the first-stage root that the helper looks at.
type guest struct {
	t    *testing.T
	root string
	done chan struct{}
}

func start(t *testing.T, limit time.Duration) *guest {
	g := &guest{t, t.TempDir(), make(chan struct{})}
	go func() { nameSystemPartition(g.root, limit); close(g.done) }()
	return g
}

func (g *guest) write(name, data string) {
	g.t.Helper()
	p := filepath.Join(g.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		g.t.Fatal(err)
	}
	// Appears complete, like the kernel's files.
	if err := os.WriteFile(p+".new", []byte(data), 0o644); err != nil {
		g.t.Fatal(err)
	}
	if err := os.Rename(p+".new", p); err != nil {
		g.t.Fatal(err)
	}
}

func (g *guest) link(dir string) string {
	s, _ := os.Readlink(filepath.Join(g.root, dir, "system"))
	return s
}

func (g *guest) eventually(what string, ok func() bool) {
	g.t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			g.t.Fatal(what)
		}
	}
}

func (g *guest) ended() {
	g.t.Helper()
	select {
	case <-g.done:
	case <-time.After(5 * time.Second):
		g.t.Fatal("still running")
	}
}

func TestNameSystemPartition(t *testing.T) {
	g := start(t, time.Minute)
	g.write(byName+"/super", "")
	g.write(device, "")
	time.Sleep(20 * time.Millisecond)
	if s := g.link(byName); s != "" {
		t.Fatalf("named %q before the partition was known", s)
	}
	g.write("sys/block/dm-0/dm/name", "system\n")
	g.eventually("no name", func() bool { return g.link(byName) == "/dev/block/dm-0" })
	// the switch of the root: /dev is somewhere else now
	if err := os.Rename(filepath.Join(g.root, "dev"), filepath.Join(g.root, "moved")); err != nil {
		t.Fatal(err)
	}
	g.ended()
	if s := g.link("moved/block/by-name"); s != "" {
		t.Fatalf("left %q behind", s)
	}
	if _, err := os.Stat(filepath.Join(g.root, "moved/block/by-name/super")); err != nil {
		t.Fatal(err)
	}
}

func TestNameSystemPartitionLeavesARealOne(t *testing.T) {
	g := start(t, time.Minute)
	g.write(byName+"/system", "partition")
	g.write(device, "")
	g.write("sys/block/dm-0/dm/name", "system\n")
	g.ended()
	if b, err := os.ReadFile(filepath.Join(g.root, byName, "system")); err != nil || string(b) != "partition" {
		t.Fatal(string(b), err)
	}
}

func TestNameSystemPartitionOtherImage(t *testing.T) {
	g := start(t, 50*time.Millisecond)
	g.write(byName+"/super", "")
	g.write(device, "")
	g.write("sys/block/dm-0/dm/name", "vendor\n")
	g.ended()
	if s := g.link(byName); s != "" {
		t.Fatalf("named %q", s)
	}
}

func TestNameSystemPartitionEndsWithTheSwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &guest{t, t.TempDir(), make(chan struct{})}
		g.write("sys/block/dm-0/dm/name", "vendor\n")
		go func() { nameSystemPartition(g.root, time.Minute); close(g.done) }()
		// With the fixture already mounted, the worker's first sleep follows its observation of /sys/block.
		synctest.Wait()
		if err := os.Rename(filepath.Join(g.root, "sys"), filepath.Join(g.root, "moved")); err != nil {
			t.Fatal(err)
		}
		g.ended()
	})
}

func TestNameSystemPartitionKeepsANameInUse(t *testing.T) {
	g := start(t, 100*time.Millisecond)
	g.write(byName+"/super", "")
	g.write(device, "")
	g.write("sys/block/dm-0/dm/name", "system\n")
	g.ended() // the root has not been switched
	if s := g.link(byName); s != "/dev/block/dm-0" {
		t.Fatalf("the name is %q", s)
	}
}
