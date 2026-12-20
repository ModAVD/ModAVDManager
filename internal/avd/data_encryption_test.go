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
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateDataEncryption(tc.kind, tc.cfg, "none", tc.windows); err == nil {
				t.Fatal("unsupported scope accepted dataEncryption=none")
			}
		})
	}
}
