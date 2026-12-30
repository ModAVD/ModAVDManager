// Package enginetmp picks the new engine's temporary directory (ANDROID_TMP) on Windows. The engine refuses to start
// when a folder on the way to it is a link or belongs to an account it does not trust (goldfish
// emulator/libs/file/private_dir.cc), for example a ModAVD folder made by another Windows account (ModAVD/ModAVD#1071).
package enginetmp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Owner is whose a folder is. The name of another account is never looked up: the report shows this.
type Owner int

const (
	OwnerUnknown Owner = iota
	OwnerSelf
	OwnerDefault // the owner Windows gives what this process creates, when that is not the account itself
	OwnerSystem
	OwnerAdmins
	OwnerInstaller // TrustedInstaller
	OwnerOther
)

// Problem is the folder the engine would stop at.
type Problem struct {
	Path  string
	Link  bool  // a link or another reparse point
	Owner Owner // when it is not a link
}

func (p *Problem) Error() string {
	if p.Link {
		return p.Path + ": link or reparse point"
	}
	return p.Path + ": owner not trusted by the engine"
}

// Fallback is the directory for the root at dir in base, the user's own %LOCALAPPDATA%; "" without one. guestctl names
// its sockets there the same way.
func Fallback(dir, base string) string {
	if base == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(dir))))
	return filepath.Join(base, "ModAVD", "tmp", hex.EncodeToString(sum[:6]))
}

// Prepare creates and returns the first directory the engine accepts: own, the one in the root at dir, or Fallback.
func Prepare(dir, own string) (string, error) {
	err := prepare(own)
	if err == nil {
		return own, nil
	}
	other := Fallback(dir, os.Getenv("LOCALAPPDATA"))
	if other == "" {
		return "", err
	}
	if ferr := prepare(other); ferr != nil {
		return "", errors.Join(err, ferr)
	}
	return other, nil
}

func prepare(path string) error {
	// Check first: nothing is left behind in a folder that is refused anyway.
	if err := Check(path); err != nil {
		return err
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return err
	}
	return Check(path)
}
