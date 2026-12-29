// Copyright 2026 qyac

package update

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/root"
)

// TestUpdateGateIsTheDeclaredCapability: updating is refused as unsupported exactly when capabilities.update says so.
func TestUpdateGateIsTheDeclaredCapability(t *testing.T) {
	isolateRetrySettings(t)
	declared := root.CurrentPlatform().Capabilities().Update
	st := New(&root.Root{Dir: t.TempDir()}, nil, Options{}).Status()
	if unsupported := st.NotUpdatableReason == "当前平台暂不支持更新"; st.Updatable || unsupported == declared {
		t.Errorf("declared %v, reason %q", declared, st.NotUpdatableReason)
	}
	_, err := SaveSettings(SourceGitHub, nil)
	if got := errs.CodeOf(err) == errs.Unsupported; got == declared {
		t.Errorf("declared %v, saving the settings answers %v", declared, err)
	}
	if _, statErr := os.Stat(settingsPath()); !declared && !os.IsNotExist(statErr) {
		t.Errorf("a refused change wrote the settings: %v", statErr)
	}
}

// These synthetic blobs are too short for either platform. On macOS the
// format check fails before the Keychain is consulted.
func TestSaveCredentialsKeepsUnavailableBlobs(t *testing.T) {
	if !root.CurrentPlatform().Capabilities().UpdateCredentials {
		t.Skip("no protected storage")
	}
	isolateRetrySettings(t)
	const cdk, token = "YWJj", "ZGVm"
	for _, tc := range []struct {
		name               string
		cdk, token         *string
		wantCDK, wantToken string
	}{
		{"source only", nil, nil, cdk, token},
		{"clear CDK", new(string), nil, "", token},
		{"clear token", nil, new(string), cdk, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(settingsFile{Source: SourceGitHub, CDK: cdk, GitHubToken: token})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(settingsPath(), data, 0600); err != nil {
				t.Fatal(err)
			}
			source := SourceMirrorChyan
			s, err := SaveCredentials(SettingsChange{Source: &source, CDK: tc.cdk, GitHubToken: tc.token})
			if err != nil || s.Source != SourceMirrorChyan || s.HasCDK() || s.githubToken != "" {
				t.Fatalf("unexpected readable settings, error: %v", err)
			}
			saved, err := os.ReadFile(settingsPath())
			if err != nil {
				t.Fatal(err)
			}
			var f settingsFile
			if json.Unmarshal(saved, &f) != nil || f != (settingsFile{Source: SourceMirrorChyan, CDK: tc.wantCDK, GitHubToken: tc.wantToken}) {
				t.Fatal("omitted or explicitly cleared credentials did not round-trip")
			}
		})
	}
}

func TestSaveCredentialsRefusesInvalidFile(t *testing.T) {
	if !supported() {
		t.Skip("no native update settings")
	}
	isolateRetrySettings(t)
	for _, input := range []string{"", "null", "{}{}", `{"unknown":"fixture"}`, `{"cdk":"fixture"`, `{"cdk":"fixture","github_token":42}`} {
		if err := os.WriteFile(settingsPath(), []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if s := LoadSettings(); s.Source != SourceGitHub || s.HasCDK() || s.githubToken != "" {
			t.Fatal("read-only fallback changed")
		}
		if _, err := SaveSettings(SourceGitHub, nil); errs.CodeOf(err) != errs.Internal || strings.Contains(err.Error(), "fixture") {
			t.Errorf("expected a non-disclosing save error, got %v", err)
		}
		after, err := os.ReadFile(settingsPath())
		if err != nil || !bytes.Equal(after, []byte(input)) {
			t.Errorf("invalid settings file changed, read error: %v", err)
		}
	}
}
