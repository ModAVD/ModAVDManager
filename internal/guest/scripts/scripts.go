// Package scripts embeds the guest scripts. It is apart from internal/guest because the guest program
// (internal/guestctl) carries them as well, and internal/guest embeds that program.
package scripts

import (
	"bytes"
	"embed"
)

//go:embed *.sh
var files embed.FS

// Dir is where the scripts go in the guest. Scripts start themselves again from there, find each other by file name,
// and a shutdown checks the one of the download disk by its hash, whoever put it there.
const Dir = "/data/local/tmp"

// The scripts of the work after a boot, which the guest program can start (internal/guest says what they do).
const (
	DownloadDisk   = "modavd-dldisk.sh"
	ResWatch       = "modavd-reswatch.sh"
	LaunchPrefetch = "modavd-prefetch.sh"
	NetProbe       = "modavd-netprobe.sh"
)

// PrefetchTool is the program LaunchPrefetch runs.
const PrefetchTool = "modavd-prefetch"

// FallbackProbeURL is what NetProbe switches to when the stock probe fails (ModAVD/ModAVD#717): reachable from
// mainland China, plain HTTP 204 over a valid certificate.
const FallbackProbeURL = "https://connect.rom.miui.com/generate_204"

// Read returns the script with any CR removed (Android's sh chokes on CRLF; .gitattributes keeps them LF, this is
// a second guard against a checkout that converted them).
func Read(name string) ([]byte, error) {
	b, err := files.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return bytes.ReplaceAll(b, []byte{'\r'}, nil), nil
}
