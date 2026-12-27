package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/logx"
)

type newInstallManager struct {
	manager
	calls int
}

func (m *newInstallManager) Wait(time.Duration) {}

func (m *newInstallManager) InstallNewAPK(_ context.Context, i int, path, pkg string) (*emu.InstallResult, error) {
	m.calls++
	return &emu.InstallResult{Index: i, APK: path, Package: pkg, Output: "Success"}, nil
}

func TestInstallNewPackageCLI(t *testing.T) {
	const pkg = "com.example.game"
	m := &newInstallManager{}
	var out, stderr bytes.Buffer
	code := run(t.Context(), []string{"--json", "install", "2", "game file.apk", "--new-package", pkg}, strings.NewReader(""), &out, &stderr, deps{
		newManager: func(string, *logx.Logger) (manager, error) { return m, nil },
	})
	var reply struct {
		OK   bool
		Data emu.InstallResult
	}
	if code != 0 || m.calls != 1 || json.Unmarshal(out.Bytes(), &reply) != nil || !reply.OK || reply.Data.Package != pkg ||
		reply.Data.Index != 2 || !filepath.IsAbs(reply.Data.APK) || filepath.Base(reply.Data.APK) != "game file.apk" {
		t.Fatalf("install exit %d: %s %s", code, out.String(), stderr.String())
	}
}
