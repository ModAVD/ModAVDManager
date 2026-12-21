package contract

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"modavd/internal/errs"
	"modavd/internal/root"
)

// StatusAdbTimeout is the standard timeout for quick adb state/boot probes.
const StatusAdbTimeout = 5 * time.Second

// CtxErr converts a canceled/expired context error into an errs.Canceled error.
func CtxErr(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return errs.Wrap(errs.Canceled, err, "已取消")
	}
	return nil
}

// RegularFile reports whether path exists and is a regular file.
func RegularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// IsSHA256Hex reports whether s is 64 lowercase hex digits.
func IsSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// WriteFileReplace writes path through <path>.<tag>.tmp and a rename over it,
// retried for up to 3 s while another process has the target open. The temp
// file is removed on failure.
func WriteFileReplace(path string, data []byte, tag string) error {
	tmp := path + "." + tag + ".tmp"
	err := os.WriteFile(tmp, data, 0o644)
	if err == nil {
		err = root.ReplaceWithRetry(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// PyList renders a list of strings the way Python repr shows one: ['a', 'b'],
// so multi-line adb output stays on one line.
func PyList(items []string) string {
	quoted := make([]string, len(items))
	for k, s := range items {
		quoted[k] = PyRepr(s)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// PyRepr is Python's repr of a str: single quotes unless the text has a single
// and no double quote; backslash, the quote, \n \r \t and other control
// characters escaped; printable non-ASCII kept.
func PyRepr(s string) string {
	quote := byte('\'')
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		quote = '"'
	}
	var b strings.Builder
	b.WriteByte(quote)
	for _, r := range s {
		switch {
		case r == '\\' || r == rune(quote):
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte(quote)
	return b.String()
}

// ConsolePortOfSerial parses "emulator-<digits>" strictly (unsigned digits only).
func ConsolePortOfSerial(serial string) (int, bool) {
	rest, ok := strings.CutPrefix(serial, "emulator-")
	if !ok || rest == "" {
		return 0, false
	}
	port := 0
	for _, ch := range rest {
		if ch < '0' || ch > '9' {
			return 0, false
		}
		port = port*10 + int(ch-'0')
	}
	return port, true
}
