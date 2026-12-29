package report

import (
	"os"
	"regexp"
	"strings"
	"unicode"
)

var (
	nativeURL        = regexp.MustCompile(`(?i)https?://[^\s<>"']+`)
	nativeEmail      = regexp.MustCompile(`[\w.+-]+@[\w.-]+\.[A-Za-z]{2,}`)
	nativeQuotedPath = regexp.MustCompile(`"(?:/|[A-Za-z]:[\\/])[^"\r\n]*"|'(?:/|[A-Za-z]:[\\/])[^'\r\n]*'`)
	nativePath       = regexp.MustCompile(`(?:^|[\s=:,(])(?:/[^\s"'<>]+|[A-Za-z]:[\\/][^\s"'<>]+)`)
	nativeIP         = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b|(?:[0-9A-Fa-f]{0,4}:){2,}[0-9A-Fa-f:.%]+`)
	nativeMAC        = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{2}:){5}[0-9a-f]{2}\b`)
	nativeUUID       = regexp.MustCompile(`(?i)\b[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\b`)
	nativeLongID     = regexp.MustCompile(`\b(?:[0-9A-Fa-f]{16,}|[A-Za-z0-9_+/=-]{32,})\b`)
	nativePhone      = regexp.MustCompile(`\b1[3-9]\d{9}\b`)
	// the CPU and GPU names a user gave an instance, as Linux passes them on the guest's kernel command line
	nativeDeviceName = regexp.MustCompile(`\bmodavd\.(?:soc|gl)_[a-z]+=\S+`)
)

// nativeSanitizer removes credential-bearing lines before replacing common
// identifiers. It is applied to every collected text file and the report itself.
// This is a local review aid; the user still reviews a package before sharing it.
// more are names of this user and computer that the environment does not have.
func nativeSanitizer(rootDir string, more []string) func(string) string {
	home, _ := os.UserHomeDir()
	hostname, _ := os.Hostname()
	identifiers := []string{rootDir, home, hostname, os.Getenv("USER"), os.Getenv("LOGNAME")}
	var short []*regexp.Regexp // two letters are common in other words: only whole words count
	for _, identifier := range more {
		if len(identifier) == 2 {
			short = append(short, regexp.MustCompile(`\b`+regexp.QuoteMeta(identifier)+`\b`))
		}
		identifiers = append(identifiers, identifier)
	}
	return func(text string) string {
		var result []string
		for _, line := range strings.Split(strings.ToValidUTF8(text, "�"), "\n") {
			if reportSecrets.MatchString(line) {
				result = append(result, "[含账号或凭据字段的整行已移除]")
				continue
			}
			for _, identifier := range identifiers {
				if len(identifier) >= 3 {
					line = strings.ReplaceAll(line, identifier, "[本机标识]")
				}
			}
			for _, re := range short {
				line = re.ReplaceAllString(line, "[本机标识]")
			}
			for _, rule := range []struct {
				re          *regexp.Regexp
				replacement string
			}{
				{nativeDeviceName, "[设备名称]"}, {nativeURL, "[URL]"}, {nativeEmail, "[邮箱]"}, {nativeQuotedPath, "[路径]"},
				{nativePath, " [路径]"}, {nativeMAC, "[MAC]"}, {nativeIP, "[IP]"},
				{nativeUUID, "[UUID]"}, {nativeLongID, "[长标识]"}, {nativePhone, "[手机号]"},
			} {
				line = rule.re.ReplaceAllString(line, rule.replacement)
			}
			line = strings.Map(func(r rune) rune {
				if unicode.IsControl(r) && r != '\t' {
					return -1
				}
				return r
			}, line)
			if runes := []rune(line); len(runes) > 2048 {
				line = string(runes[:2048]) + "[截断]"
			}
			result = append(result, line)
		}
		return strings.Join(result, "\n")
	}
}
