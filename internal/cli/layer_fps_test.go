package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/logx"
	"modavd/internal/testutil"
)

type fpsManager struct {
	manager
	calls int
	fail  bool
}

func (m *fpsManager) Wait(time.Duration) {}
func (m *fpsManager) Shell(_ context.Context, i int, command string, _ time.Duration) (*emu.ShellResult, error) {
	m.calls++
	if m.fail || i != 3 {
		return nil, errors.New("org.example.private " + command)
	}
	return &emu.ShellResult{Output: testutil.LayerFPSOutput(command)}, nil
}

func (m *fpsManager) invoke(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out, log bytes.Buffer
	d := deps{newManager: func(string, *logx.Logger) (manager, error) { return m, nil }}
	code := run(t.Context(), args, strings.NewReader(""), &out, &log, d)
	if strings.Contains(out.String()+log.String(), "org.example.private") {
		t.Fatal("leaked device identity")
	}
	return code, out.String()
}

func TestLayerFPSCLI(t *testing.T) {
	m := new(fpsManager)
	code, out := m.invoke(t, "layer-fps", "3", "--json")
	var response struct {
		OK   bool
		Data emu.LayerFPSResult
	}
	if err := json.Unmarshal([]byte(out), &response); err != nil || code != 0 || !response.OK || response.Data.PresentFPS != 60 || response.Data.Presented != 180 || response.Data.Intervals != 179 || m.calls != 5 {
		t.Fatalf("code=%d calls=%d output=%q", code, m.calls, out)
	}
}

func TestLayerFPSCLIRejectsExtraInput(t *testing.T) {
	for _, args := range [][]string{{"layer-fps"}, {"layer-fps", "5"}, {"layer-fps", "3", "com.example.other"}, {"layer-fps", "3", "--", "id"}, {"layer-fps", "3", "--command=id"}} {
		m := new(fpsManager)
		if code, _ := m.invoke(t, args...); code == 0 || m.calls != 0 {
			t.Fatalf("accepted %q", args)
		}
	}
}

func TestLayerFPSCLIFailureIsPrivate(t *testing.T) {
	m := &fpsManager{fail: true}
	code, out := m.invoke(t, "--verbose", "--json", "layer-fps", "3")
	if code == 0 || m.calls != 1 || !strings.Contains(out, `"ok":false`) || strings.Contains(out, `"data"`) {
		t.Fatalf("code=%d output=%s", code, out)
	}
}
