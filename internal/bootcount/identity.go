package bootcount

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"time"

	"modavd/internal/host"
)

const (
	production      = "production"
	development     = "development"
	testEnvironment = "test"
)

func environment(release, developmentRoot bool) string {
	if os.Getenv("MODAVD_REGRESS_MANAGER") != "" || os.Getenv("MODAVD_E2E_INSTANCES") != "" {
		return testEnvironment
	}
	if !release || developmentRoot {
		return development
	}
	return production
}

// Serialize ID creation, daily claims and opt-out across the GUI and CLI.
// Never hold this lock while collecting boot data or talking to Sentry.
func countLock(d string) (*host.FileLock, error) {
	lock, ok, err := host.Lock(filepath.Join(d, "boot-count.lock"), time.Second)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, os.ErrDeadlineExceeded
	}
	return lock, nil
}

// Keep IDs outside sentDir, whose contents expire daily.
func idPath(d, env string) string {
	return filepath.Join(d, "boot-count-"+env+".id")
}

func clearIDs(d string) error {
	for _, env := range []string{production, development, testEnvironment} {
		if err := os.Remove(idPath(d, env)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// userID is called with countLock held. Only a fixed-size random value can leave this file.
func userID(d, env string) (string, error) {
	path := idPath(d, env)
	var id [16]byte
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() != int64(hex.EncodedLen(len(id))) {
			return "", os.ErrInvalid
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		if len(data) != hex.EncodedLen(len(id)) {
			return "", os.ErrInvalid
		}
		if _, err := hex.Decode(id[:], data); err != nil {
			return "", err
		}
		return hex.EncodeToString(id[:]), nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	value := hex.EncodeToString(id[:])
	f, err := os.CreateTemp(d, ".boot-count-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(value)
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return "", err
	}
	return value, nil
}
