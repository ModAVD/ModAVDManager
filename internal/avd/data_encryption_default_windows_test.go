//go:build windows

package avd

import (
	"os"
	"testing"

	"modavd/internal/engine"
)

func TestCreateDataEncryptionDefaultOnNextPlay(t *testing.T) {
	r := nextRoot(t)
	for _, tc := range []struct {
		idx   int
		opt   CreateOptions
		wantN bool
	}{
		{1, CreateOptions{DataEncryptionAuto: true}, true},
		{2, CreateOptions{DataEncryption: "encrypted"}, false},
		{3, CreateOptions{DataEncryption: "none"}, true},
		{4, CreateOptions{}, false}, // library default stays encrypted
	} {
		tc.opt.Engine, tc.opt.MemoryMB, tc.opt.CPU, tc.opt.DataPartitionGB, tc.opt.FPS = engine.Next, 6144, 6, AutoDataPartitionGB, 60
		if _, err := Create(r, tc.idx, tc.opt); err != nil {
			t.Fatalf("%d: %v", tc.idx, err)
		}
		meta := r.InstanceMeta(tc.idx)
		_, has := meta.Get(DataEncryptionKey).Str()
		if has != tc.wantN {
			t.Fatalf("%d: key written = %v, want %v", tc.idx, has, tc.wantN)
		}
		want := DataEncryptionEncrypted
		if tc.wantN {
			want = DataEncryptionNone
		}
		if got := DataEncryptionMeta(meta); got != want {
			t.Fatalf("%d: mode %q, want %q", tc.idx, got, want)
		}
	}
}

func TestCreateDataEncryptionAutoOnClassicStaysEncrypted(t *testing.T) {
	r := nextRoot(t)
	if _, err := Create(r, 1, CreateOptions{Engine: engine.Classic, MemoryMB: 6144, CPU: 6,
		DataPartitionGB: AutoDataPartitionGB, FPS: 60, DataEncryptionAuto: true}); err != nil {
		t.Fatalf("classic with the new default must not error: %v", err)
	}
	if _, ok := r.InstanceMeta(1).Get(DataEncryptionKey).Str(); ok {
		t.Fatal("classic instance got a dataEncryption key")
	}
	if _, err := Create(r, 2, CreateOptions{Engine: engine.Classic, MemoryMB: 6144, CPU: 6,
		DataPartitionGB: AutoDataPartitionGB, FPS: 60, DataEncryption: "none"}); err == nil {
		t.Fatal("explicit none on classic must still error")
	}
}

func TestRegisterCopyKeepsSourceDataEncryption(t *testing.T) {
	r := nextRoot(t)
	for idx, auto := range map[int]bool{1: true, 2: false} {
		if _, err := Create(r, idx, CreateOptions{Engine: engine.Next, MemoryMB: 6144, CPU: 6,
			DataPartitionGB: AutoDataPartitionGB, FPS: 60, DataEncryptionAuto: auto}); err != nil {
			t.Fatal(err)
		}
		src, err := ReadIni(ConfigPath(r, idx))
		if err != nil {
			t.Fatal(err)
		}
		dst := idx + 5 // 6, 7
		if err := os.Mkdir(Dir(r, dst), 0o755); err != nil {
			t.Fatal(err)
		}
		meta := r.InstanceMeta(idx).Clone()
		if _, err := RegisterCopy(r, dst, src, "", meta); err != nil {
			t.Fatal(err)
		}
		if got, want := DataEncryptionMeta(r.InstanceMeta(dst)), DataEncryptionMeta(r.InstanceMeta(idx)); got != want {
			t.Fatalf("copy of %d: %q, source %q", idx, got, want)
		}
	}
}
