//go:build windows

package diag

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"modavd/internal/logx"
)

func logcatTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() {
		deadline := time.Now().Add(2 * time.Second)
		for {
			err := os.RemoveAll(dir)
			if !errors.Is(err, syscall.ERROR_DIR_NOT_EMPTY) || time.Now().After(deadline) {
				if err != nil {
					t.Errorf("logcat test cleanup: %v", err)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	return dir
}

func numberedLog(i, count int) []byte {
	var b bytes.Buffer
	for n := 0; n < count; n++ {
		fmt.Fprintf(&b, "instance=%d sequence=%06d payload=abcdefghijk\n", i, n)
	}
	return b.Bytes()
}

func readLogcatSegments(t *testing.T, dir string, i int) ([]byte, []string) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, fmt.Sprintf("logcat-mas_%d-*.txt", i)))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(paths)
	var all []byte
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) > 0 && b[len(b)-1] != '\n' {
			t.Fatalf("record split across files: %s", path)
		}
		all = append(all, b...)
	}
	return all, paths
}

func TestLogcatRotationPreservesNumberedLines(t *testing.T) {
	for _, chunk := range []int{1, 7, 63, 4096} {
		t.Run(strconv.Itoa(chunk), func(t *testing.T) {
			dir := logcatTestDir(t)
			w, err := NewLogcatWriter(dir, 2, 127, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { w.Close() })
			input := numberedLog(2, 60)
			for p := input; len(p) > 0; {
				n := min(chunk, len(p))
				if got, err := w.Write(p[:n]); err != nil || got != n {
					t.Fatalf("write %d: %d, %v", n, got, err)
				}
				p = p[n:]
			}
			got, paths := readLogcatSegments(t, dir, 2)
			if len(paths) < 3 || !bytes.Equal(got, input) {
				t.Fatalf("%d segments; numbered stream changed: got %d, want %d bytes", len(paths), len(got), len(input))
			}
			for _, path := range paths[:len(paths)-1] {
				st, _ := os.Stat(path)
				if st.Size() < 127 || st.Size() > 127+int64(len(numberedLog(2, 1))) {
					t.Fatalf("segment size %d", st.Size())
				}
			}
		})
	}
}

func TestLogcatRotationRetentionAndActiveHandle(t *testing.T) {
	for _, total := range []bool{false, true} {
		t.Run(fmt.Sprint(total), func(t *testing.T) {
			dir := logcatTestDir(t)
			var pruneErr error
			w, err := NewLogcatWriter(dir, 0, 90, func() {
				keep, maxBytes := 2, int64(1<<30)
				if total {
					keep, maxBytes = 100, 180
				}
				_, _, pruneErr = PruneLogDir(dir, 0, keep, maxBytes, logx.Nop())
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { w.Close() })
			if _, err := w.Write(numberedLog(0, 80)); err != nil || pruneErr != nil {
				t.Fatalf("write/prune: %v / %v", err, pruneErr)
			}
			_, paths := readLogcatSegments(t, dir, 0)
			if len(paths) > 3 || len(paths) < 2 {
				t.Fatalf("old segments not pruned: %q", paths)
			}
			active := w.file.Name()
			old := time.Unix(1, 0)
			if err := os.Chtimes(active, old, old); err != nil {
				t.Fatal(err)
			}
			if _, _, err := PruneLogDir(dir, 0, 0, 0, logx.Nop()); err != nil {
				t.Fatal(err)
			}
			if busy, _ := FileInUse(active); !busy {
				t.Fatal("current file is not protected")
			}
			files, err := ManagedLogFiles(dir)
			if err != nil || len(files) != 1 || files[0].Path != active {
				t.Fatalf("current file/old-segment cleanup: %v, %v", files, err)
			}
		})
	}
}

func TestLogcatRotationInstancesAndSameSecondRestart(t *testing.T) {
	dir := logcatTestDir(t)
	var wg sync.WaitGroup
	for _, i := range []int{0, 1} {
		wg.Go(func() {
			for range 2 {
				w, err := NewLogcatWriter(dir, i, 95, nil)
				if err != nil {
					t.Error(err)
					return
				}
				_, err = w.Write(numberedLog(i, 20))
				if err := errors.Join(err, w.Close()); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	for _, i := range []int{0, 1} {
		got, paths := readLogcatSegments(t, dir, i)
		want := bytes.Repeat(numberedLog(i, 20), 2)
		if len(paths) < 6 || !bytes.Equal(got, want) {
			t.Fatalf("instance %d mixed, truncated or repeated its stream", i)
		}
	}
}

func TestLogcatRotationRestartAfterPruningKeepsNameOrder(t *testing.T) {
	dir := logcatTestDir(t)
	w, err := NewLogcatWriter(dir, 0, 90, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(numberedLog(0, 20)); err != nil {
		t.Fatal(err)
	}
	last := filepath.Base(w.file.Name())
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := PruneLogDir(dir, 0, 1, 1<<30, logx.Nop()); err != nil {
		t.Fatal(err)
	}
	w, err = NewLogcatWriter(dir, 0, 90, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if next := filepath.Base(w.file.Name()); next <= last {
		t.Fatalf("restart reused an earlier timestamp: %s <= %s", next, last)
	}
}

func TestLogcatRotationFailureKeepsPreviousFile(t *testing.T) {
	dir := logcatTestDir(t)
	w, err := NewLogcatWriter(dir, 0, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Write([]byte("first\n")); err != nil {
		t.Fatal(err)
	}
	w.dir = w.file.Name()
	if n, err := w.Write([]byte("second\n")); err == nil || n != 0 {
		t.Fatalf("failed rotation reported %d, %v", n, err)
	}
	got, err := os.ReadFile(w.file.Name())
	if err != nil || string(got) != "first\n" {
		t.Fatalf("previous segment changed: %q, %v", got, err)
	}
}
