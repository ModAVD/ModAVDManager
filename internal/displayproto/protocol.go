// Package displayproto holds the v1 window wire and journal rules shared by
// the ADB credential reader, the macOS transport and the window record.
package displayproto

import (
	"bytes"
	"encoding/json"
	"io"
)

const (
	Version         = 1
	InputLockPrefix = "mv.input."
)

func ValidID(id string) bool         { return LowerHex(id, 32) }
func ValidRendezvous(id string) bool { return LowerHex(id, 16) }

func LowerHex(s string, size int) bool {
	if len(s) != size {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// ValidCredential permits a raw JSON string payload without escapes.
// Keep it in the caller's mutable slice so that it can be erased.
func ValidCredential(value []byte) bool {
	if len(value) == 0 || len(value) > 8192 {
		return false
	}
	for _, b := range value {
		if b < '!' || b > '~' || b == '"' || b == '\\' {
			return false
		}
	}
	return true
}

// DecodeFields consumes exactly the given v1 object. The map belongs
// to the caller for this decode only. Field order and whitespace are free.
func DecodeFields(data []byte, fields map[string]any, optional ...string) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	if open, err := d.Token(); err != nil || open != json.Delim('{') {
		return false
	}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return false
		}
		delete(fields, key)
	}
	for _, key := range optional {
		delete(fields, key)
	}
	if close, err := d.Token(); err != nil || close != json.Delim('}') || len(fields) != 0 {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}
