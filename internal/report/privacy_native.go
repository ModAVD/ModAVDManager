package report

import (
	"cmp"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	nativeColor = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
	// the CPU and GPU names a user gave an instance, as Linux passes them on the guest's kernel command line
	nativeDeviceName = regexp.MustCompile(`\bmodavd\.(?:soc|gl)_[a-z]+=\S+`)
	// a line of /etc/group or /etc/passwd: emulator-check and the emulator print the one of kvm, with its members
	nativeAccounts = regexp.MustCompile(`[\w.-]+:[x*!]:\d+:[^\]]*`)
	nativeURL      = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s<>"']+`)
	// user:password@host without a scheme; the user may be an e-mail address
	nativeLogin      = regexp.MustCompile(`(?:[^\s"'<>()\[\]{}=,;|:@/：，；（）]+@)?[^\s"'<>()\[\]{}=,;|:@/：，；（）]+:[^\s:@]\S*@[^\s"'<>,;)\]]+`)
	nativeEmail      = regexp.MustCompile(`[\w.+-]+@[\w.-]+\.[A-Za-z]{2,}`)
	nativeQuotedPath = regexp.MustCompile(`"(?:/|[A-Za-z]:[\\/])[^"]*"|'(?:/|[A-Za-z]:[\\/])[^']*'`)
	nativeMAC        = regexp.MustCompile(`(?:[0-9A-Fa-f]{2}[:-]){5,}[0-9A-Fa-f]{2}`)
	nativeColons     = regexp.MustCompile(`([0-9A-Fa-f.]*:[0-9A-Fa-f.]*:[0-9A-Fa-f:.]*)(?:%[\w.-]+)?`)
	nativeIPv4       = regexp.MustCompile(`(\d+\.\d+\.\d+\.\d+)(?::\d+)?`)
	nativeVersion    = regexp.MustCompile(`(?i)(?:version|revision|release|\bv)[\s:=("']*$`)
	nativeUUID       = regexp.MustCompile(`(?i)\b[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\b`)
	nativeLongID     = regexp.MustCompile(`\b(?:[0-9A-Fa-f]{16,}|[A-Za-z0-9_+/=-]{32,})\b`)
	nativePhone      = regexp.MustCompile(`\b1[3-9]\d{9}\b`)
	// names many computers and accounts have: removing them would only take words out of the report
	nativeCommonName = regexp.MustCompile(`(?i)^(?:localhost|linux|ubuntu|debian|fedora|arch|archlinux|mac|root|user|android|modavd|kvm)$`)
)

const (
	nativeMark = "[本机标识]"
	nativeHome = "/~" // stands for the home folder until the paths are removed
)

// nativeIdentity is what names this user and computer.
type nativeIdentity struct {
	homes, hosts, users []string
	release             string // the kernel's; four numbers in it are not an address
}

// localIdentity is what the environment tells.
func localIdentity() nativeIdentity {
	home, _ := os.UserHomeDir()
	host, _ := os.Hostname()
	return nativeIdentity{homes: []string{home}, hosts: []string{host}, users: []string{os.Getenv("USER"), os.Getenv("LOGNAME")}}
}

// names matches the users and hosts in any letter case, a host with whatever domain follows it. nil: there are none.
func (id nativeIdentity) names() *regexp.Regexp {
	type name struct{ text, suffix string }
	var all []name
	for _, user := range id.users {
		all = append(all, name{user, ""})
	}
	for _, host := range id.hosts {
		short, domain, _ := strings.Cut(host, ".")
		all = append(all, name{short, `(?:\.[\w-]+)*`})
		if strings.Contains(domain, ".") { // not "local", which is a common word
			all = append(all, name{domain, ""})
		}
	}
	// the longest first: a user's name can be a part of the host's
	slices.SortStableFunc(all, func(a, b name) int { return cmp.Compare(len(b.text), len(a.text)) })
	var patterns []string
	for _, n := range all {
		pattern := regexp.QuoteMeta(n.text)
		if len(n.text) < 2 || nativeCommonName.MatchString(n.text) {
			continue
		}
		if len(n.text) == 2 { // two letters are common in other words
			pattern = `\b` + pattern + `\b`
		}
		patterns = append(patterns, pattern+n.suffix)
	}
	if patterns == nil {
		return nil
	}
	return regexp.MustCompile(`(?i)(?:` + strings.Join(patterns, "|") + `)`)
}

// nativeSanitizer removes credential-bearing lines before replacing common
// identifiers. It is applied to every collected text file and the report itself.
// This is a local review aid; the user still reviews a package before sharing it.
// Its output must not go through it again: a replacement can name what a credential line does.
func nativeSanitizer(rootDir string, id nativeIdentity) func(string) string {
	type folder struct {
		re          *regexp.Regexp
		replacement string
	}
	var folders []folder
	add := func(dir, replacement string) {
		if dir = strings.TrimRight(dir, `/\`); len(dir) >= 3 {
			folders = append(folders, folder{regexp.MustCompile(`(?i)` + regexp.QuoteMeta(dir)), replacement})
		}
	}
	add(rootDir, nativeMark) // what is below it stays readable
	for _, home := range id.homes {
		add(home, nativeHome)
	}
	names := id.names()
	numbers := nativeIPv4.FindAllString(id.release, -1)
	hideIPv4 := func(before, match, _ string) string {
		address, _, _ := strings.Cut(match, ":")
		for part := range strings.SplitSeq(address, ".") {
			if n, err := strconv.Atoi(part); err != nil || n > 255 {
				return match
			}
		}
		if slices.Contains(numbers, address) || nativeVersion.MatchString(before[max(0, len(before)-24):]) {
			return match
		}
		return "[IP]"
	}
	return func(text string) string {
		var result []string
		for _, line := range strings.Split(strings.ToValidUTF8(text, "�"), "\n") {
			// first, so that no invisible character splits what is looked for
			line = nativeColor.ReplaceAllString(line, "")
			line = strings.ReplaceAll(strings.TrimRight(line, "\r"), "\r", " ")
			line = strings.Map(func(r rune) rune {
				if unicode.IsControl(r) && r != '\t' {
					return -1
				}
				return r
			}, line)
			if reportSecrets.MatchString(line) {
				result = append(result, "[含账号或凭据字段的整行已移除]")
				continue
			}
			for _, dir := range folders {
				line = replaceMatches(line, dir.re, func(_, match, after string) string {
					if next, _ := utf8.DecodeRuneInString(after); next == '-' || next == '_' || unicode.IsLetter(next) || unicode.IsDigit(next) {
						return match // another folder, whose name only starts like this one's
					}
					return dir.replacement
				})
			}
			line = nativeDeviceName.ReplaceAllString(line, "[设备名称]")
			line = nativeAccounts.ReplaceAllString(line, "[用户组]")
			line = nativeURL.ReplaceAllString(line, "[URL]")
			line = nativeLogin.ReplaceAllString(line, "[登录信息]")
			line = nativeEmail.ReplaceAllString(line, "[邮箱]")
			line = nativeQuotedPath.ReplaceAllString(line, "[路径]")
			line = hidePaths(line)
			line = replaceMatches(line, nativeMAC, hideMAC)
			line = replaceMatches(line, nativeColons, hideIPv6)
			line = replaceMatches(line, nativeIPv4, hideIPv4)
			line = nativeUUID.ReplaceAllString(line, "[UUID]")
			line = nativeLongID.ReplaceAllString(line, "[长标识]")
			line = nativePhone.ReplaceAllString(line, "[手机号]")
			if names != nil {
				line = names.ReplaceAllString(line, nativeMark)
			}
			if runes := []rune(line); len(runes) > 2048 {
				line = string(runes[:2048]) + "[截断]"
			}
			result = append(result, line)
		}
		return strings.Join(result, "\n")
	}
}

// replaceMatches is ReplaceAllStringFunc for a replacement that depends on what is around the match.
func replaceMatches(line string, re *regexp.Regexp, replace func(before, match, after string) string) string {
	var out strings.Builder
	end := 0
	for _, at := range re.FindAllStringIndex(line, -1) {
		out.WriteString(line[end:at[0]])
		out.WriteString(replace(line[:at[0]], line[at[0]:at[1]], line[at[1]:]))
		end = at[1]
	}
	return out.String() + line[end:]
}

func asciiWord(r rune) bool {
	return r == '_' || '0' <= r && r <= '9' || 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z'
}

// hidePaths replaces absolute paths. A slash inside a word ("and/or", "avd/mas_1.avd") starts none.
func hidePaths(line string) string {
	var out strings.Builder
	end := 0
	for i := 0; i < len(line); {
		n := pathLength(line, i)
		if n == 0 {
			i++
			continue
		}
		out.WriteString(line[end:i])
		out.WriteString("[路径]")
		i += n
		end = i
	}
	return out.String() + line[end:]
}

// pathLength is the length of the absolute path that starts at i, 0 when none does.
func pathLength(line string, i int) int {
	rest := line[i:]
	before, _ := utf8.DecodeLastRuneInString(line[:i])
	switch {
	case rest[0] == '/':
		home := false // also right after a letter, as in -L/home/...
		for _, prefix := range []string{nativeHome, "/home/", "/Users/"} {
			home = home || strings.HasPrefix(rest, prefix)
		}
		if !home && (asciiWord(before) || strings.HasSuffix(line[:i], nativeMark)) {
			return 0
		}
		if !home && unicode.IsLetter(before) && (len(rest) < 2 || !asciiWord(rune(rest[1])) && rest[1] != '.') {
			return 0 // a slash between Chinese words
		}
	case len(rest) > 2 && rest[1] == ':' && (rest[2] == '/' || rest[2] == '\\') && asciiWord(rune(rest[0])):
		if asciiWord(before) {
			return 0
		}
	default:
		return 0
	}
	escaped := false
	end := strings.IndexFunc(rest, func(r rune) bool {
		stop := !escaped && (unicode.IsSpace(r) || strings.ContainsRune(`"'<>`, r))
		escaped = r == '\\'
		return stop
	})
	if end < 0 {
		end = len(rest)
	}
	if end = len(strings.TrimRight(rest[:end], ")]},;.:")); end < 2 {
		return 0
	}
	return end
}

func hideMAC(before, match, after string) string {
	last, _ := utf8.DecodeLastRuneInString(before)
	next, _ := utf8.DecodeRuneInString(after)
	if unicode.IsDigit(last) || unicode.IsDigit(next) {
		return match // a part of a longer number, such as a date
	}
	return "[MAC]"
}

// hideIPv6 gets anything with two colons. An address has "::" or eight groups, which no time of day has; "::"
// between names is C++.
func hideIPv6(before, match, after string) string {
	text, _, _ := strings.Cut(match, "%")
	start, end := 0, len(text)
	if last, _ := utf8.DecodeLastRuneInString(before); last != '_' && asciiWord(last) {
		start = strings.IndexAny(text, ":.") // the end of that word
		start = len(text) - len(strings.TrimLeft(text[start:], ":."))
	} else if strings.HasPrefix(text, ":") && !strings.HasPrefix(text, "::") {
		start = 1
	}
	if next, _ := utf8.DecodeRuneInString(after); len(text) == len(match) && next != '_' && asciiWord(next) {
		end = len(strings.TrimRight(text[:strings.LastIndexAny(text, ":.")], ":."))
	} else {
		end = len(strings.TrimRight(text, "."))
		if strings.HasSuffix(text[:end], ":") && !strings.HasSuffix(text[:end], "::") {
			end--
		}
	}
	if start >= end {
		return match
	}
	address := text[start:end]
	if len(address) > 2 && strings.Contains(address, "::") || strings.Count(address, ":") >= 7 {
		return text[:start] + "[IP]" + text[end:]
	}
	return match
}
