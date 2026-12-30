package guestctl

import (
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
)

// testKey is shaped like a public key of adb; seed tells two apart.
func testKey(seed byte, change ...func([]byte)) string {
	b := make([]byte, adbKeySize)
	for i := 8; i < adbKeySize-4; i++ {
		b[i] = seed + byte(i)
	}
	n := uint32(seed)<<8 | 1
	inverse := n
	for range 5 {
		inverse *= 2 - n*inverse
	}
	binary.LittleEndian.PutUint32(b, 64)
	binary.LittleEndian.PutUint32(b[4:], -inverse)
	binary.LittleEndian.PutUint32(b[8:], n)
	binary.LittleEndian.PutUint32(b[adbKeySize-4:], 65537)
	for _, f := range change {
		f(b)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func TestADBKey(t *testing.T) {
	key := testKey(3)
	for _, text := range []string{key, key + "\n", key + " user@host\r\n", key + " unknown@未知"} {
		if got := ADBKey(text); got != key {
			t.Errorf("%.20q...: got %.20q", text, got)
		}
	}
	bad := map[string]string{
		"nothing":      "",
		"spaces":       " \n",
		"text":         "-----BEGIN PRIVATE KEY-----",
		"cut":          key[:len(key)-4],
		"two in one":   key + key,
		"wrong length": testKey(3, func(b []byte) { b[0] = 32 }),
		"wrong n0inv":  testKey(3, func(b []byte) { b[4]++ }),
		"exponent":     testKey(3, func(b []byte) { b[adbKeySize-1] = 1 }),
		"shell":        "$(reboot)" + key,
	}
	for name, text := range bad {
		if got := ADBKey(text); got != "" {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestWithADBKey(t *testing.T) {
	a, b := testKey(1), testKey(2)
	for _, c := range []struct{ name, file, want string }{
		{"no file", "", b + "\n"},
		{"another key", a + " modavd@modavd\n", a + " modavd@modavd\n" + b + "\n"},
		{"no line end", a + " x@y", a + " x@y\n" + b + "\n"},
		{"order and blank lines stay", "\n" + a + "\n\n# x\n", "\n" + a + "\n\n# x\n" + b + "\n"},
	} {
		if got, added := withADBKey([]byte(c.file), b); string(got) != c.want || !added {
			t.Errorf("%s: added %v\n%s", c.name, added, strings.ReplaceAll(string(got), "A", ""))
		}
	}
	for _, file := range []string{b, b + "\n", a + "\n" + b + " user@host\n"} {
		if got, added := withADBKey([]byte(file), b); added || string(got) != file {
			t.Error("a key that is there was added again")
		}
	}
}
