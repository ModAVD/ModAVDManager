// SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	_ "embed"
	"encoding/base64"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"modavd/internal/gamesource"
)

// BrowseSourceApps enriches only the dialog. CLI output and the original browse
// response remain compatible. External sources list apps; they never run the
// local-source size/resource scan just to display a label.
func (m *Service) BrowseSourceApps(ctx context.Context, source gamesource.Source, target int) ([]ImportApp, error) {
	if source.Kind == "modavd" {
		return m.sourceApps(ctx, source, target, browseAppNames)
	}
	d, err := m.gameSource(ctx, source, noImportTarget)
	if err != nil {
		return nil, err
	}
	defer d.disconnect()
	apps, err := externalBrowseApps(ctx, d)
	if err == nil && ctx.Err() == nil && d.offline == nil && !d.direct {
		gamesource.HoldPlayer(source)
	}
	return apps, err
}

func externalBrowseApps(ctx context.Context, d importDevice) ([]ImportApp, error) {
	pkgs, err := packageList(ctx, d, "-3")
	if err != nil {
		return nil, err
	}
	names, err := browseAppNames(ctx, d, pkgs)
	if err != nil {
		return nil, err
	}
	apps := make([]ImportApp, 0, len(pkgs))
	for _, pkg := range pkgs {
		apps = append(apps, ImportApp{Package: pkg, Name: names[pkg]})
	}
	return apps, nil
}

//go:embed applabels/classes.dex
var labelDex []byte

// The shell-only helper reads package metadata, not APK contents or app data.
// Send one fixed-size command (no package list on the Windows command line).
// mktemp makes concurrent browsers independent; ART requires read-only dex on
// recent guests. Never install an APK, launch a game, or elevate to read labels.
func labelCommand() string {
	return `umask 077; dir=$(mktemp -d /data/local/tmp/modavd-app-labels.XXXXXXXX) || exit 1; ` +
		`trap 'rm -f "$dir/labels.dex"; rmdir "$dir"' 0; trap 'exit 1' HUP INT TERM; ` +
		`printf %s '` + base64.StdEncoding.EncodeToString(labelDex) + `' | base64 -d > "$dir/labels.dex" && ` +
		`chmod 400 "$dir/labels.dex" && CLASSPATH="$dir/labels.dex" app_process / org.modavd.importer.AppLabels`
}

func browseAppNames(ctx context.Context, d importDevice, pkgs []string) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d.offline != nil || len(pkgs) == 0 {
		return nil, nil
	}
	lookup, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out, err := d.shell(lookup, labelCommand())
	if err != nil {
		return nil, ctx.Err()
	} // canceled dialog vs optional lookup failed
	known := make(map[string]string, len(pkgs))
	for _, pkg := range pkgs {
		known[pkg] = ""
	}
	for row := range strings.SplitSeq(out, "\n") {
		pkg, value, ok := strings.Cut(strings.TrimSpace(row), "\t")
		if _, requested := known[pkg]; !ok || !requested || len(value) > 4096 {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(value)
		if err != nil || !utf8.Valid(raw) {
			continue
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
		if name != "" && name != pkg {
			known[pkg] = name
		}
	}
	return known, ctx.Err()
}
