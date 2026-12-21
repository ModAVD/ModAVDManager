package ui

import (
	"testing"

	"modavd/internal/errs"
)

func TestGameStartOptions(t *testing.T) {
	app, bad := "com.example.app/.Main", "bad;exit"
	for _, tc := range []struct {
		name                      string
		launch                    *string
		game, supported, headless bool
		code                      string
	}{
		{"desktop", &app, true, true, false, ""},
		{"no display", &app, true, true, true, errs.Unsupported},
		{"unsupported", &app, true, false, false, errs.Unsupported},
		{"missing target", nil, true, true, false, errs.InvalidArgument},
		{"bad target", &bad, true, false, false, errs.InvalidArgument},
		{"ordinary headless", nil, false, false, true, ""},
		{"ordinary desktop", &app, false, false, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opt, err := startOptions(tc.launch, tc.game, tc.supported, tc.headless)
			if tc.code != "" {
				if err == nil || errs.CodeOf(err) != tc.code {
					t.Fatalf("got %v, want %s", err, tc.code)
				}
				return
			}
			if err != nil || opt.Game != tc.game || opt.Window == tc.headless || opt.Headless != tc.headless ||
				(opt.Launch == nil) != (tc.launch == nil) || opt.Launch != nil && opt.Launch.String() != *tc.launch {
				t.Fatal(opt, err)
			}
		})
	}
}
