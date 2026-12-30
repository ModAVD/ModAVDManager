package adb

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSigningKey(t *testing.T) {
	old := keyHome
	defer func() { keyHome = old }()
	keyHome = func() (string, error) { return "", errors.New("none") }
	if SigningKey() != "" {
		t.Error("a key without a profile")
	}
	home := t.TempDir()
	keyHome = func() (string, error) { return home, nil }
	// adb.exe does not look there either.
	t.Setenv("ANDROID_USER_HOME", t.TempDir())
	if SigningKey() != "" {
		t.Error("a key without a file")
	}
	b := make([]byte, 524)
	for at, v := range map[int]uint32{0: 64, 4: ^uint32(0), 8: 1, 520: 65537} {
		binary.LittleEndian.PutUint32(b[at:], v)
	}
	key := base64.StdEncoding.EncodeToString(b)
	os.Mkdir(filepath.Join(home, ".android"), 0o755)
	pub := filepath.Join(home, ".android", "adbkey.pub")
	os.WriteFile(pub, []byte(key+" someone@computer"), 0o644)
	if SigningKey() != key {
		t.Error("the key was not read, or its comment was")
	}
	os.WriteFile(pub, []byte("damaged"), 0o644)
	if SigningKey() != "" {
		t.Error("a damaged file gave a key")
	}
}
