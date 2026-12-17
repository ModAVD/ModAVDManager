package instsettings

import (
	"net/url"
	"strconv"
	"strings"
)

// ValidCaptivePortalHTTPSURL accepts only an explicit HTTPS URL on a DNS name.
// A local hostname or literal IP isn't suitable for testing Internet reachability.
// The destination is used verbatim. Credentials, even an empty query or fragment,
// and raw characters that would require URL escaping are rejected.
func ValidCaptivePortalHTTPSURL(value string) bool {
	if len(value) > 2048 || !strings.HasPrefix(value, "https://") ||
		strings.ContainsAny(value, "?#\\") || strings.IndexFunc(value, func(c rune) bool { return c <= ' ' || c >= 127 }) >= 0 {
		return false
	}
	u, err := url.Parse(value)
	if err != nil || u.User != nil || u.String() != value || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	name := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if len(name) > 253 || !strings.Contains(name, ".") || strings.HasSuffix(name, ".localhost") ||
		strings.HasSuffix(name, ".local") || strings.HasSuffix(name, ".home.arpa") {
		return false
	}
	labels := strings.Split(name, ".")
	tld := labels[len(labels)-1]
	if tld == "" || tld[0] < 'a' || tld[0] > 'z' {
		return false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
