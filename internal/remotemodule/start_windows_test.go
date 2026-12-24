package remotemodule

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/testutil"
)

// The module here is a copy of the test program, which behaves as one when it is started with these arguments.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		fmt.Fprintln(os.Stderr, strings.Join(os.Args[1:], " "))
		io.Copy(os.Stdout, os.Stdin) // until its input is closed
		if _, err := os.Stat(filepath.Join(filepath.Dir(os.Args[0]), "stubborn")); err == nil {
			time.Sleep(time.Minute)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func installSelf(t *testing.T) (dir, sum string) {
	t.Helper()
	dir = testutil.TempDir(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := copyFile(self, Path(dir)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(data)
	return dir, hex.EncodeToString(h[:])
}

func TestStart(t *testing.T) {
	dir, sum := installSelf(t)
	if _, err := Start(dir, strings.Repeat("0", 64), false); !errors.Is(err, ErrChanged) {
		t.Fatalf("another file: %v", err)
	}
	if _, err := Start(filepath.Join(dir, "nowhere"), sum, false); !errors.Is(err, ErrChanged) {
		t.Fatalf("no file: %v", err)
	}
	for _, c := range []struct {
		public bool
		args   string
	}{{false, "serve --interface 1"}, {true, "serve --interface 1 --public"}} {
		p, err := Start(dir, sum, c.public)
		if err != nil {
			t.Fatal(err)
		}
		if line, err := bufio.NewReader(p.Status).ReadString('\n'); strings.TrimSpace(line) != c.args {
			t.Errorf("started with %q %v, want %q", line, err, c.args)
		}
		if _, err := io.WriteString(p.Conn, "hello"); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, 5)
		if _, err := io.ReadFull(p.Conn, got); err != nil || string(got) != "hello" {
			t.Fatalf("%q %v", got, err)
		}
		if err := os.WriteFile(Path(dir), []byte("x"), 0o600); err == nil {
			t.Error("the file could be replaced while it runs")
		}
		if err := os.Rename(Path(dir), Path(dir)+".old"); err == nil {
			t.Error("the file could be moved away while it runs")
		}
		began := time.Now()
		p.Stop()
		p.Stop()
		p.Release()
		if _, err := p.Conn.Read(got); err == nil {
			t.Error("its pipe is still open")
		}
		if took := time.Since(began); took >= leaveTime {
			t.Errorf("it took %v to end by itself", took)
		}
		if err := Verify(dir, sum); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStopStubborn(t *testing.T) {
	t.Parallel()
	dir, sum := installSelf(t)
	if err := os.WriteFile(filepath.Join(dir, "stubborn"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Start(dir, sum, false)
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	p.Conn.Close() // as the server of its requests does
	select {
	case <-p.Done:
	case <-time.After(20 * time.Second):
		t.Fatal("it still runs")
	}
	if took := time.Since(began); took < leaveTime {
		t.Errorf("ended after %v already", took)
	}
	if err := os.Remove(Path(dir)); err != nil {
		t.Errorf("its file is still held: %v", err)
	}
}
