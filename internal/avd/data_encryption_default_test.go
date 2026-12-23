package avd

import (
	"testing"

	"modavd/internal/engine"
	"modavd/internal/jsonord"
)

func playConfig() *Ini {
	c := NewIni()
	c.Set("target", "android-37.0")
	c.Set("tag.id", "google_apis_playstore")
	c.Set("PlayStore.enabled", "yes")
	c.Set("abi.type", "x86_64")
	c.Set("hw.cpu.arch", "x86_64")
	return c
}

func TestResolveDataEncryptionDefault(t *testing.T) {
	play := playConfig()
	nonPlay := NewIni()
	nonPlay.Set("target", "android-37.0")
	nonPlay.Set("tag.id", "google_apis")
	for _, tc := range []struct {
		name    string
		kind    engine.Kind
		cfg     *Ini
		value   string
		auto    bool
		windows bool
		want    string
		wantErr bool
	}{
		{"not given, supported -> none", engine.Next, play, "", true, true, DataEncryptionNone, false},
		{"explicit encrypted -> no key", engine.Next, play, "encrypted", false, true, "", false},
		{"explicit none", engine.Next, play, "none", false, true, DataEncryptionNone, false},
		{"not given, non-windows -> encrypted", engine.Next, play, "", true, false, "", false},
		{"not given, classic -> encrypted", engine.Classic, play, "", true, true, "", false},
		{"not given, non-play -> encrypted", engine.Next, nonPlay, "", true, true, "", false},
		{"explicit none, unsupported -> error", engine.Classic, play, "none", false, true, "", true},
		{"explicit none with auto, unsupported -> error", engine.Next, nonPlay, "none", true, true, "", true},
		{"bad value", engine.Next, play, "bogus", true, true, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveDataEncryption(tc.kind, tc.cfg, tc.value, tc.auto, tc.windows)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("got %q, %v; want %q, err=%v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestDataEncryptionMetaMissingKeyIsEncrypted(t *testing.T) {
	meta := jsonord.NewObject().Obj()
	if got := DataEncryptionMeta(meta); got != DataEncryptionEncrypted {
		t.Fatalf("existing instance without key = %q, want encrypted", got)
	}
	meta.Set(DataEncryptionKey, jsonord.NewString(DataEncryptionNone))
	if got := DataEncryptionMeta(meta); got != DataEncryptionNone {
		t.Fatalf("none = %q", got)
	}
}
