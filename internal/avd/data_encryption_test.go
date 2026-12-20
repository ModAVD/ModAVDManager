package avd

import (
	"testing"

	"modavd/internal/engine"
)

func TestValidateDataEncryptionScopeAndEncryptedDefault(t *testing.T) {
	play := NewIni()
	play.Set("target", "android-37.0")
	play.Set("tag.id", "google_apis_playstore")
	play.Set("PlayStore.enabled", "yes")
	play.Set("abi.type", "x86_64")
	play.Set("hw.cpu.arch", "x86_64")
	if err := validateDataEncryption(engine.Next, play, "none", true); err != nil {
		t.Fatalf("supported Play instance rejected: %v", err)
	}
	if err := validateDataEncryption(engine.Next, play, "encrypted", true); err != nil {
		t.Fatalf("encrypted input should preserve default: %v", err)
	}
	cases := []struct {
		name    string
		kind    engine.Kind
		cfg     *Ini
		windows bool
	}{
		{"non-windows", engine.Next, play, false},
		{"classic", engine.Classic, play, true},
		{"non-play", engine.Next, func() *Ini {
			c := NewIni()
			c.Set("target", "android-37.0")
			c.Set("tag.id", "google_apis")
			c.Set("PlayStore.enabled", "no")
			return c
		}(), true},
		{"non-x86", engine.Next, func() *Ini {
			c := NewIni()
			c.Set("target", "android-37.0")
			c.Set("tag.id", "google_apis_playstore")
			c.Set("PlayStore.enabled", "yes")
			c.Set("abi.type", "arm64-v8a")
			c.Set("hw.cpu.arch", "arm64")
			return c
		}(), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateDataEncryption(tc.kind, tc.cfg, "none", tc.windows); err == nil {
				t.Fatal("unsupported scope accepted dataEncryption=none")
			}
		})
	}
}

func TestNormalizeDataEncryptionSharedEnum(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"", ""}, {" encrypted ", ""}, {"NONE", DataEncryptionNone},
	} {
		got, err := NormalizeDataEncryption(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("NormalizeDataEncryption(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	if _, err := NormalizeDataEncryption("bogus"); err == nil {
		t.Fatal("invalid dataEncryption value was accepted")
	}
}
