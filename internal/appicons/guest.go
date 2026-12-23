// SPDX-License-Identifier: AGPL-3.0-or-later

// Package appicons is the apps of an instance with their icons, as the manager's page shows them: the guest command
// that reads them (AppIcons.java) and the cache under <root>\app-icons, from which they are shown while the instance
// is off too. Everything that comes from the guest is external data: it is checked before it is kept.
package appicons

import (
	_ "embed"
	"encoding/base64"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"modavd/internal/appproxy"
	"modavd/internal/root"
)

//go:embed classes.dex
var dex []byte

// The lines of AppIcons.java.
const (
	linePrefix = "modavd-app\t"
	endLine    = "modavd-apps-end"
)

const (
	maxApps      = 2000
	maxNameRunes = 200
)

// Command is the one guest command that reads the apps, as the adb shell user: the embedded dex goes into a private
// temporary folder, read-only (ART requires that on recent guests), and is removed afterwards. Nothing is installed
// and no activity is started. The caller bounds its time.
func Command() string {
	return `umask 077; dir=$(mktemp -d /data/local/tmp/modavd-app-icons.XXXXXXXX) || exit 1; ` +
		`trap 'rm -f "$dir/icons.dex"; rmdir "$dir"' 0; trap 'exit 1' HUP INT TERM; ` +
		`printf %s '` + base64.StdEncoding.EncodeToString(dex) + `' | base64 -d > "$dir/icons.dex" && ` +
		`chmod 400 "$dir/icons.dex" && CLASSPATH="$dir/icons.dex" app_process / org.modavd.icons.AppIcons`
}

// App is one app as the guest reported it.
type App struct {
	Package string
	Name    string // "" when it has none but its package name
	System  bool
	Icon    []byte // the PNG, not checked yet (Save does); nil when there is none
}

// Parse reads Command's output. adb and the guest may put other lines in between, which are ignored, as are lines
// that are not whole, ModAVD's own packages and a package's second line. ok is false when the list did not arrive
// whole (no end line) or names no app, so that the caller keeps what it has.
func Parse(out string) (apps []App, ok bool) {
	seen := map[string]bool{}
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == endLine {
			return apps, len(apps) > 0
		}
		rest, found := strings.CutPrefix(line, linePrefix)
		if !found || len(apps) >= maxApps {
			continue
		}
		fields := strings.Split(rest, "\t")
		if len(fields) != 4 {
			continue
		}
		pkg, system := fields[0], fields[1]
		if !appproxy.ValidPackage(pkg) || (system != "0" && system != "1") || seen[pkg] ||
			slices.Contains(root.OwnPackages, pkg) {
			continue
		}
		seen[pkg] = true
		apps = append(apps, App{Package: pkg, System: system == "1", Name: appName(pkg, fields[2]), Icon: iconBytes(fields[3])})
	}
	return nil, false
}

// appName is the name in value, one line without control characters; "" when it is bad or only the package name.
func appName(pkg, value string) string {
	if len(value) > 4096 {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil || !utf8.Valid(raw) {
		return ""
	}
	name := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, string(raw)))
	if r := []rune(name); len(r) > maxNameRunes {
		name = strings.TrimSpace(string(r[:maxNameRunes]))
	}
	if name == pkg {
		return ""
	}
	return name
}

func iconBytes(value string) []byte {
	if value == "" || len(value) > base64.StdEncoding.EncodedLen(MaxIconBytes) {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(data) > MaxIconBytes { // padding lets two more bytes through the length check above
		return nil
	}
	return data
}
