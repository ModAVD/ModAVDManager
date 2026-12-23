package remotemodule

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

// program is as much of an exe as Inspect looks at.
func program(machine, flags uint16, more string) []byte {
	var b bytes.Buffer
	b.WriteString("MZ")
	b.Write(make([]byte, 0x3a))
	binary.Write(&b, binary.LittleEndian, uint32(0x40))
	b.WriteString("PE\x00\x00")
	binary.Write(&b, binary.LittleEndian, pe.FileHeader{Machine: machine, Characteristics: flags})
	b.WriteString(strings.Repeat("\x00", 200) + more)
	return b.Bytes()
}

const good = "MODAVD-REMOTE-MODULE interface=1 version=0.1.0;"

func write(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(testutil.TempDir(t), "any name.exe")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInspect(t *testing.T) {
	const x64, arm = pe.IMAGE_FILE_MACHINE_AMD64, pe.IMAGE_FILE_MACHINE_ARM64
	for name, c := range map[string]struct {
		data []byte
		want string // of the error
	}{
		"a module":             {program(x64, 0, good), ""},
		"said twice":           {program(x64, 0, good+good), ""},
		"no program":           {[]byte(good), "不是远程访问模块"},
		"empty":                {nil, "不是远程访问模块"},
		"another program":      {program(x64, 0, "hello"), "不是远程访问模块"},
		"the manager itself":   {program(x64, 0, `MODAVD-REMOTE-MODULE interface=([0-9]{1,4}) version=`), "不是远程访问模块"},
		"two different ones":   {program(x64, 0, good+strings.Replace(good, "0.1.0", "0.2.0", 1)), "不是远程访问模块"},
		"for another computer": {program(arm, 0, good), "不适用于"},
		"a library":            {program(x64, pe.IMAGE_FILE_DLL, good), "不适用于"},
		"a newer interface":    {program(x64, 0, strings.Replace(good, "interface=1", "interface=2", 1)), "接口版本是 2"},
	} {
		info, err := Inspect(write(t, c.data))
		if c.want == "" {
			if err != nil || info.Version != "0.1.0" || len(info.Sum) != 64 {
				t.Errorf("%s: %+v %v", name, info, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

func TestInstall(t *testing.T) {
	dir := filepath.Join(testutil.TempDir(t), "phone-module")
	first, err := Install(write(t, program(pe.IMAGE_FILE_MACHINE_AMD64, 0, good)), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(dir, first.Sum); err != nil {
		t.Fatal(err)
	}
	second, err := Install(write(t, program(pe.IMAGE_FILE_MACHINE_AMD64, 0, "other "+good)), dir)
	if err != nil || second.Sum == first.Sum {
		t.Fatal(second, err)
	}
	if err := Verify(dir, first.Sum); !errors.Is(err, ErrChanged) {
		t.Fatalf("the file before: %v", err)
	}
	if _, err := Install(write(t, []byte("no")), dir); err == nil {
		t.Fatal("installed something else")
	}
	if err := Verify(dir, second.Sum); err != nil {
		t.Fatalf("after a refused import: %v", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Fatalf("left over: %v", left)
	}
	if err := errors.Join(Remove(dir), Remove(dir)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the folder is still there: %v", err)
	}
	if err := Verify(dir, second.Sum); !errors.Is(err, ErrChanged) {
		t.Fatalf("no file: %v", err)
	}
}
