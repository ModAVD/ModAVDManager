package contract

import (
	"modavd/internal/jsonord"
	"strings"
)

// GuestStatusMarker separates script start output from its subsequent status.
const GuestStatusMarker = "--modavd-status--"

// CutGuestStatus splits shell output after the marker and preserves the section text.
func CutGuestStatus(out string) (before, status string) {
	before, status, found := strings.Cut(out, GuestStatusMarker)
	if !found {
		return out, ""
	}
	return before, strings.TrimLeft(status, "\r\n")
}

// WithGuestStatus queries status under the same guest root context as startup.
func WithGuestStatus(start, remote string) string {
	return start + "; echo " + GuestStatusMarker + "; su 0 sh " + remote + " status"
}

// ParseGuestStatusLines maps key/value lines without normalizing keys.
func ParseGuestStatusLines(out string) map[string]string {
	lines := map[string]string{}
	for _, line := range OutputLines(out) {
		key, value, _ := strings.Cut(line, ":")
		lines[key] = strings.TrimSpace(value)
	}
	return lines
}

// OrText returns the fallback for an empty string.
func OrText(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// Tail truncates trimmed output without splitting a UTF-8 rune.
func Tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	cut := len(s) - n
	for cut < len(s) && (s[cut]&0xC0) == 0x80 {
		cut++
	}
	return s[cut:]
}

// OutputLines splits guest output on LF, CRLF or CR, without a trailing empty line.
func OutputLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func JSONTruthy(v *jsonord.Value) bool {
	switch v.Kind() {
	case jsonord.Bool:
		b, _ := v.BoolVal()
		return b
	case jsonord.Number:
		f, ok := v.Float()
		return !ok || f != 0
	case jsonord.String:
		s, _ := v.Str()
		return s != ""
	case jsonord.Array:
		return len(v.Items()) > 0
	case jsonord.Object:
		return v.Obj() != nil && v.Obj().Len() > 0
	}
	return false
}

func LastNonEmptyLine(out string) string {
	lines := OutputLines(out)
	for k := len(lines) - 1; k >= 0; k-- {
		if line := strings.TrimSpace(lines[k]); line != "" {
			return line
		}
	}
	return ""
}
