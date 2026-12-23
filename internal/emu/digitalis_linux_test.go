package emu

import (
	"os"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/emu/ksu"
	"modavd/internal/engine"
	"modavd/internal/instsettings"
)

func TestDigitalisOptIn(t *testing.T) {
	const play = "system-images/android-37.0/google_apis_playstore/x86_64/"
	const selectDigitalis = "next_translator = \"digitalis\"\n"
	const enable = "next_kernelsu = \"on\"\n"
	for _, tc := range []struct {
		name, image, config string
		want                bool
	}{
		{"default", play, "", false},
		{"no root", play, selectDigitalis, false},
		{"automatic", play, selectDigitalis + "next_kernelsu = \"auto\"", false},
		{"off", play, selectDigitalis + "next_kernelsu = \"off\"", false},
		{"no translator", play, enable, false},
		{"invalid", play, enable + "next_translator = \"unknown\"", false},
		{"malformed", play, enable + selectDigitalis + "[broken", false},
		{"google", play, enable + "next_translator = \"google\"", false},
		{"auto", play, enable + "next_translator = \"auto\"", false},
		{"non Play", "system-images/android-37.0/google_apis/x86_64/", enable + selectDigitalis, false},
		{"other API", "system-images/android-36/google_apis_playstore/x86_64/", enable + selectDigitalis, false},
		{"enabled", play, enable + selectDigitalis, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			instance := &avd.Instance{Dir: t.TempDir(), Engine: engine.Next, Config: avd.NewIni()}
			instance.Config.Set("image.sysdir.1", tc.image)
			if err := os.WriteFile(instsettings.Path(instance.Dir), []byte("[guest]\n"+tc.config), 0600); err != nil {
				t.Fatal(err)
			}
			settings, _ := instsettings.Load(instance.Dir, func(string) string { return "" })
			if got := launchWithDigitalis(instance, settings); got != tc.want {
				t.Fatalf("launchWithDigitalis = %v, want %v", got, tc.want)
			}
		})
	}
	if !strings.Contains(string(instsettings.Template(engine.Next)), "next_translator") ||
		strings.Contains(string(instsettings.Template(engine.Classic)), "next_translator") {
		t.Fatal("wrong translator template")
	}
}

func TestDigitalisBootArgument(t *testing.T) {
	for _, tc := range []struct {
		digest, ramdisk string
		play, want      bool
	}{
		{ksu.DigitalisDigest, "ksu.img", true, true},
		{ksu.DigitalisDigest, "", true, false},
		{ksu.DigitalisDigest, "ksu.img", false, false},
		{"wrong arg", "ksu.img", true, false},
		{"", "ksu.img", true, false},
	} {
		args, err := hostlaunch.NextArgs("mas_0", 23010, 4096, hostlaunch.ArgsOptions{
			GPUMode: "host", NextPlay: tc.play, NextRamdisk: tc.ramdisk, NextDigitalis: tc.digest,
		})
		if err != nil || strings.Contains(strings.Join(args, " "), contract.NextDigitalisBootArg) != tc.want {
			t.Fatalf("args = %v, err = %v", args, err)
		}
	}
}
