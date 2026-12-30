package guestctl

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"strings"
)

// adbKeySize is Android's RSA public key structure for the only size adb uses, 2048 bits: the length in words, n0inv,
// the modulus, R squared and the exponent.
const adbKeySize = 4 + 4 + 256 + 256 + 4

// ADBKey returns the key in the text of an adbkey.pub without the "user@host" after it, "" when it is not a public key
// of adb. Both sides check: what passes goes into a file that decides who may control Android.
func ADBKey(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return ""
	}
	b, err := base64.StdEncoding.Strict().DecodeString(fields[0])
	if err != nil || len(b) != adbKeySize {
		return ""
	}
	word := func(at int) uint32 { return binary.LittleEndian.Uint32(b[at:]) }
	// n0inv is -1/n modulo 2^32, so the two multiply to -1.
	if word(0) != 256/4 || word(4)*word(8) != ^uint32(0) {
		return ""
	}
	if e := word(adbKeySize - 4); e != 3 && e != 65537 {
		return ""
	}
	return fields[0]
}

// withADBKey appends key to the content of an adb_keys file, one key per line. Nothing else in it changes. false: the
// key is there already.
func withADBKey(file []byte, key string) ([]byte, bool) {
	for line := range bytes.Lines(file) {
		if f := bytes.Fields(line); len(f) > 0 && string(f[0]) == key {
			return file, false
		}
	}
	out := bytes.Clone(file)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return append(out, key+"\n"...), true
}
