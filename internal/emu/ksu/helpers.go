package ksu

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/appproxy"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/guest"
)

const DefaultBootTimeout = contract.DefaultBootTimeout

const (
	LinkerImagePath      = "/apex/com.android.runtime/bin/linker64"
	LinkerAliasPath      = "/data/local/tmp/linker64.alias"
	linkerAliasCacheName = "linker64.alias"
	linkerImagePath      = LinkerImagePath
	linkerAliasTimeout   = 120 * time.Second
	linkerStateScript    = `echo "orig=$(sha256sum ` + LinkerImagePath + ` | cut -d' ' -f1)"; ` +
		`echo "alias=$(sha256sum ` + LinkerAliasPath + ` 2>/dev/null | cut -d' ' -f1)"`
	nextProxyFile    = "proxy/" + guest.ProxyDaemonName
	nextProxyConfig  = "proxy/" + appproxy.ConfigName
	NextServiceFiles = "boot-completed.sh " + nextProxyFile + " " + nextProxyConfig + " " + guest.AppKeepalive
)

func (g GuestIO) shell(command string, timeout time.Duration) adb.Result {
	return g.Shell(command, timeout)
}

func (g GuestIO) adb(timeout time.Duration, args ...string) adb.Result {
	return g.ADB(timeout, args...)
}

// ReadLinkerAliasRecord reads path; ok=false when it is missing or not a complete record.
func ReadLinkerAliasRecord(path string) (r LinkerAliasRecord, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return LinkerAliasRecord{}, false
	}
	if json.Unmarshal(b, &r) != nil || !contract.IsSHA256Hex(r.OrigSHA256) || !contract.IsSHA256Hex(r.FixSHA256) {
		return LinkerAliasRecord{}, false
	}
	return r, true
}

// WriteLinkerAliasRecord writes r to path (the next boot's reuse).
func WriteLinkerAliasRecord(path string, r LinkerAliasRecord) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// ParseLinkerState reads linkerStateScript's two hashes ("" for a missing copy).
func ParseLinkerState(out string) (orig, alias string) {
	for _, line := range contract.OutputLines(out) {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "orig="); ok {
			orig = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "alias="); ok {
			alias = strings.TrimSpace(v)
		}
	}
	return orig, alias
}

func parseLinkerState(out string) (orig, alias string) { return ParseLinkerState(out) }

func (s Service) linkerIO(ctx context.Context, inst *avd.Instance) *LinkerIO {
	if s.LinkerIO == nil {
		return &LinkerIO{}
	}
	return s.LinkerIO(ctx, inst)
}

func fileSHA256(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func copyFileBytes(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}
