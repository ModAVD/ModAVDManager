//go:build linux

package emu

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/root"
)

func TestStockProfileOptIn(t *testing.T) {
	const play = "system-images/android-37.0/google_apis_playstore/x86_64/"
	const on = "[guest]\nnext_kernelsu = \"on\"\n"
	const model = "xiaomi-14"
	for _, tc := range []struct {
		name, file, image, profile string
		optIn, launch              bool
	}{
		{"default", "", play, model, false, false},
		{"automatic", "[guest]\nnext_kernelsu = \"auto\"\n", play, model, false, false},
		{"off", "[guest]\nnext_kernelsu = \"off\"\n", play, model, false, false},
		{"invalid value", "[guest]\nnext_kernelsu = \"maybe\"\n", play, model, false, false},
		{"broken file", on + "[broken\n", play, model, false, false},
		{"non Play", on, "system-images/android-37.0/google_apis/x86_64/", model, false, false},
		{"no profile", on, play, "", true, false},
		{"reset", on, play, avd.DefaultDeviceProfile, true, false},
		{"unknown", on, play, model + " extra", true, false},
		{"selected", on, play, model, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := &avd.Instance{Dir: t.TempDir(), Name: "mas_1", Engine: engine.Next, Config: avd.NewIni()}
			in.Config.Set("image.sysdir.1", tc.image)
			in.Config.Set("modavd.deviceProfile", tc.profile)
			if tc.file != "" {
				if err := os.WriteFile(instsettings.Path(in.Dir), []byte(tc.file), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// The shared settings resolver also returns "on" for auto. Only
			// a valid per-instance choice is consent to load the extra files.
			settings, _ := instsettings.Load(in.Dir, func(string) string { return "" })
			if got := stockKernelSUOptIn(in, settings); got != tc.optIn {
				t.Fatalf("opt-in = %t, want %t", got, tc.optIn)
			}
			launch := launchWithProfile(in, settings)
			if launch != tc.launch {
				t.Fatalf("launch with profile = %t, want %t", launch, tc.launch)
			}
			options := hostlaunch.ArgsOptions{GPUMode: "host", NextDeviceProfile: in.DeviceProfile()}
			if launch {
				options.NextRamdisk = "fixture.img"
			}
			args, err := launchArgsFor(in.Engine, in, 23010, 4096, options)
			if err != nil {
				t.Fatal(err)
			}
			line := strings.Join(args, " ")
			if slices.Contains(args, "-ramdisk") != tc.launch ||
				strings.Contains(line, avd.DeviceProfileBootArg) != tc.launch ||
				(tc.launch && !strings.Contains(line, avd.DeviceProfileBootArg+model)) {
				t.Fatalf("unexpected launch arguments: %v", args)
			}
		})
	}
}

func TestStockProfileUnavailableWithoutVerifiedFiles(t *testing.T) {
	m := bootTestManager(t)
	i := 1
	if _, err := m.Create(t.Context(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(instsettings.Path(in.Dir), []byte("[guest]\nnext_kernelsu = \"on\"\n"))
	check := func() {
		t.Helper()
		opts, err := m.DeviceOptions(t.Context(), i)
		if err != nil || opts.ProfileAvailable {
			t.Fatalf("incomplete package: options=%+v err=%v", opts, err)
		}
		id := "xiaomi-14"
		if _, err := m.Update(t.Context(), i, UpdateRequest{DeviceProfile: &id}); errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("set profile with incomplete package: %v", err)
		}
	}
	check() // No kernel.
	kernel := filepath.Join(m.Root.SDK(), root.NextSystemImageTarget(), "kernel-ranchu")
	write(kernel, []byte("bad header"))
	check()
	header := make([]byte, 0x300)
	copy(header[0x202:], "HdrS")
	binary.LittleEndian.PutUint16(header[0x20e:], 0x40)
	copy(header[0x240:], "6.12.1-android16-test")
	write(kernel, header)
	p, dir, err := m.nextKernelSU()
	if err != nil {
		t.Fatal(err)
	}
	check() // The kernel matches, but its files are missing.
	for _, file := range p.Files {
		if !file.IsManager {
			write(filepath.Join(dir, file.Name), []byte("invalid"))
		}
	}
	check() // Presence alone does not make a package valid.
	got, err := m.instance(i)
	if err != nil || got.DeviceProfile() != avd.DefaultDeviceProfile {
		t.Fatalf("profile changed despite rejection: %v", err)
	}
}

func TestStockProfileRestartPortHandoff(t *testing.T) {
	calls := 0
	probe := func(ports []int) ([]int, error) {
		if !slices.Equal(ports, []int{23010, 23011, 23012}) {
			t.Fatalf("wrong ports %v", ports)
		}
		calls++
		if calls == 1 {
			return ports[:1], nil
		}
		return nil, nil
	}
	if err := waitProfilePorts(t.Context(), 23010, probe); err != nil || calls != 2 {
		t.Fatalf("calls=%d error=%v", calls, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := waitProfilePorts(ctx, 23010, probe); err == nil || calls != 2 {
		t.Fatalf("cancellation ignored, calls=%d error=%v", calls, err)
	}
}

func TestStockLinkerOptIn(t *testing.T) {
	const play = "system-images/android-37.0/google_apis_playstore/x86_64/"
	const on = "next_kernelsu = \"on\"\n"
	const alias = "next_linker_alias = true\n"
	for _, tc := range []struct {
		name, settings, image, abi string
		want                       bool
	}{
		{"enabled", on + alias, play, "x86_64", true},
		{"default", "", play, "x86_64", false},
		{"kernel only", on, play, "x86_64", false},
		{"no kernel", alias, play, "x86_64", false},
		{"kernel auto", "next_kernelsu = \"auto\"\n" + alias, play, "x86_64", false},
		{"kernel off", "next_kernelsu = \"off\"\n" + alias, play, "x86_64", false},
		{"invalid", on + alias + "[broken\n", play, "x86_64", false},
		{"non Play", on + alias, "system-images/android-37.0/google_apis/x86_64/", "x86_64", false},
		{"other ABI", on + alias, play, "arm64-v8a", false},
		{"other API", on + alias, strings.Replace(play, "37.0", "36.0", 1), "x86_64", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := &avd.Instance{Dir: t.TempDir(), Engine: engine.Next, Config: avd.NewIni()}
			in.Config.Set("image.sysdir.1", tc.image)
			in.Config.Set("abi.type", tc.abi)
			if err := os.WriteFile(instsettings.Path(in.Dir), []byte("[guest]\n"+tc.settings), 0600); err != nil {
				t.Fatal(err)
			}
			s, _ := instsettings.Load(in.Dir, func(string) string { return "" })
			if got := launchWithLinker(in, s); got != tc.want {
				t.Fatalf("launchWithLinker = %v, want %v", got, tc.want)
			}
		})
	}
}
