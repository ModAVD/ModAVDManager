package guestime

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Set by the Mac package builder to the digest of the exact companion it
// includes. A detached manager with no pin cannot opt into this transport.
var DarwinIMESHA256 string

func validDigest(hash string) bool {
	_, err := hex.DecodeString(hash)
	return len(hash) == 64 && hash == strings.ToLower(hash) && err == nil
}

func DarwinAPK() string {
	if !validDigest(DarwinIMESHA256) {
		return ""
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	for _, role := range []string{"/tools/modavd", "/tools/modavd-manager", "/ModAVD.app/Contents/MacOS/ModAVD"} {
		if dir, ok := strings.CutSuffix(exe, role); ok && filepath.IsAbs(dir) {
			file := filepath.Join(dir, "extras", "modavd-ime.apk")
			st, err := os.Lstat(file)
			if err == nil && st.Mode().IsRegular() && st.Size() > 0 && st.Size() < 4<<20 && FileSHA256(file) == DarwinIMESHA256 {
				return file
			}
		}
	}
	return ""
}

// The Play image forbids the shell from looking inside other apps' fd
// directories. Ask the pinned service itself for both descriptors, then
// match the complete abstract socket set reported by the kernel. Ignore all
// unrelated service dump output, including the default IME's editor state.
const peerCommand = `set -e
p=$(pm path --user 0 org.modavd.ime)
case "$p" in package:/data/app/*/base.apk) ;; *) exit 1 ;; esac
hash=$(sha256sum "${p#package:}")
echo "APK ${hash%% *}"
cmd package list packages -U --user 0 org.modavd.ime | awk '$1=="package:org.modavd.ime" && NF==2 {print "PKG",substr($2,5)}'
[ "$(settings get secure default_input_method)" = org.modavd.ime/.HostImeService ]
dumpsys activity service org.modavd.ime/.HostImeService modavd-peer | awk '
$1=="SERVICE" && $2=="org.modavd.ime/.HostImeService" && $4~/^pid=[0-9]+$/ && $5=="user=0" {print "PID",substr($4,5)}
$1=="ModAVDPeer" {print $1,$2,$3,$4,$5}'
awk '$8=="@modavd_ime" {print "SOCK",$5,$6,$7}' /proc/net/unix
echo END`

var errPeer = errors.New("host IME connection could not be verified")

func checkPeer(text, expected string) error {
	if !validDigest(expected) {
		return errPeer
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) != 7 || lines[0] != "APK "+expected || lines[6] != "END" {
		return errPeer
	}
	fields := strings.Fields(lines[3])
	if len(fields) != 5 || fields[0] != "ModAVDPeer" || lines[1] != "PKG "+fields[1] || lines[2] != "PID "+fields[2] || fields[3] == fields[4] {
		return errPeer
	}
	for i, field := range fields[1:] {
		n, err := strconv.ParseUint(field, 10, 64)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != field || i == 0 && (n < 10000 || n >= 100000) {
			return errPeer
		}
	}
	listener, connection := "SOCK 0001 01 "+fields[3], "SOCK 0001 03 "+fields[4]
	if lines[4] == listener && lines[5] == connection || lines[4] == connection && lines[5] == listener {
		return nil
	}
	return errPeer
}
