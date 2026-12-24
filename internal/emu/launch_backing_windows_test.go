package emu

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	emudisk "modavd/internal/emu/disk"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

func TestNextColdLaunchStopsBeforeLosingKeyDisk(t *testing.T) {
	m := imageChoiceManager(t, false, true, true)
	noQemuProcesses(t)
	withVar(t, &hostDiskFree, func(string) (uint64, error) { return 1 << 40, nil })
	i := nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := strictEngine(in)
	if err != nil {
		t.Fatal(err)
	}
	dir, imageDir := in.Dir, filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir)
	if err := m.prepareNextKeyDisk(t.Context(), in, spec, false); err != nil {
		t.Fatalf("first boot without an overlay: %v", err)
	}
	if err := m.Root.EditInstanceMeta(i, func(o *jsonord.Obj) error {
		o.Set("initialized", jsonord.NewBool(true))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	setup := m.setupMarkerPath(i)
	data := filepath.Join(dir, "userdata.img.qcow2")
	base := filepath.Join(imageDir, "encryptionkey.img")
	writeTestFile(t, setup, "previous setup")
	writeTestFile(t, data, "existing data")
	writeTestFile(t, base, "original image")
	savedFind := startFindQemu
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return host.Process{}, false, nil }
	t.Cleanup(func() { startFindQemu = savedFind })
	regPath := avd.IniPath(m.Root, i)
	reg, err := avd.ReadIni(regPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(t.TempDir(), "old", root.AvdDir, in.Name+".avd"), dir} {
		reg.Set("path", p)
		if err := avd.WriteIni(regPath, reg); err != nil {
			t.Fatal(err)
		}
		paths := []string{m.Root.MetadataPath(), regPath, avd.ConfigPath(m.Root, i), setup, data}
		before := make([][32]byte, len(paths))
		for j, path := range paths {
			before[j] = fileHash(t, path)
		}
		if _, err := m.Start(t.Context(), i, StartOptions{}); errs.CodeOf(err) != errs.PrecheckFailed ||
			!strings.Contains(err.Error(), "已停止开机以保留原文件") {
			t.Fatalf("must stop even if the registration was edited manually: %v", err)
		}
		for j, path := range paths {
			if fileHash(t, path) != before[j] {
				t.Errorf("preflight changed %s", path)
			}
		}
	}
	if err := os.Remove(base); err != nil {
		t.Fatal(err)
	}
	if err := m.prepareNextKeyDisk(t.Context(), in, spec, false); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("both key files missing from an initialized Play instance: %v", err)
	}
}

func TestNextKeyDiskMove(t *testing.T) {
	for _, mode := range []string{
		"moved", "created", "wrong raw", "wrong old root", "old instance still present",
		"old base still present", "wrong data", "missing data", "nonportable sdk", "snapshots",
		"bad format", "changed copy", "rebase failure", "wrong chain", "check failure", "canceled",
		"relative wrong raw", "relative missing data", "manual ini", "manual confirmed",
		"manual wrong id", "manual wrong sdk", "custom registration",
	} {
		t.Run(mode, func(t *testing.T) {
			m, _, i, dir, imageDir := nextCloneSetup(t)
			in, err := m.instance(i)
			if err != nil {
				t.Fatal(err)
			}
			spec, err := strictEngine(in)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.Root.EditInstanceMeta(i, func(o *jsonord.Obj) error {
				o.Set("initialized", jsonord.NewBool(true))
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			created := mode == "created"
			old := filepath.Join(t.TempDir(), "original package")
			if created {
				old = m.Root.Dir
			}
			ini := avd.IniPath(m.Root, i)
			reg, err := avd.ReadIni(ini)
			if err != nil {
				t.Fatal(err)
			}
			previousDir := filepath.Join(old, root.AvdDir, in.Name+".avd")
			reg.Set("path", previousDir)
			if err := avd.WriteIni(ini, reg); err != nil {
				t.Fatal(err)
			}
			const raw = "synthetic raw base"
			base := filepath.Join(imageDir, "encryptionkey.img")
			overlay := filepath.Join(dir, "encryptionkey.img.qcow2")
			data := filepath.Join(dir, spec.DataDiskOverlay())
			dataBase := filepath.Join(dir, spec.DataDisk[0])
			former := filepath.Join(old, root.SDKDir, spec.ImageSysdir, "encryptionkey.img")
			rel, err := filepath.Rel(dir, base)
			if err != nil {
				t.Fatal(err)
			}
			rel = filepath.ToSlash(rel)
			writeTestFile(t, base, raw)
			writeTestFile(t, data, "instance data")
			writeTestFile(t, dataBase, "local data base")
			switch mode {
			case "wrong raw", "relative wrong raw":
				writeTestFile(t, base, "X"+raw[1:])
			case "manual ini", "manual confirmed", "manual wrong id", "manual wrong sdk", "custom registration":
				if mode != "custom registration" {
					reg.Set("path", dir)
					if mode != "manual ini" {
						id, sdk := in.Name, filepath.Join(old, root.SDKDir)
						if mode == "manual wrong id" {
							id = "mas_9"
						}
						if mode == "manual wrong sdk" {
							sdk = imageDir
						}
						writeTestFile(t, filepath.Join(dir, "hardware-qemu.ini"),
							fmt.Sprintf("avd.id = %s\nandroid.avd.home = %s\nandroid.sdk.root = %s\n", id, filepath.Join(old, root.AvdDir), sdk))
					}
				} else {
					reg.Set("path.rel", "other")
				}
				if err := avd.WriteIni(ini, reg); err != nil {
					t.Fatal(err)
				}
			case "wrong old root":
				former = filepath.Join(t.TempDir(), root.SDKDir, spec.ImageSysdir, "encryptionkey.img")
			case "old instance still present":
				writeTestFile(t, filepath.Join(previousDir, "config.ini"), "another instance")
			case "old base still present":
				writeTestFile(t, former, raw)
			case "missing data", "relative missing data":
				if err := os.Remove(dataBase); err != nil {
					t.Fatal(err)
				}
			case "nonportable sdk":
				if err := m.Root.EditMetadata(func(o *jsonord.Obj) (bool, error) {
					o.Set("sdkRoot", jsonord.NewString(m.Root.SDK()))
					return true, nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if strings.HasPrefix(mode, "relative ") {
				former = rel
			}
			writeTestFile(t, overlay, former)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rebases := 0
			key := emudisk.KeyOverlay{Path: overlay, Base: base, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))}
			key.Run = func(_ context.Context, _ time.Duration, args ...string) ([]byte, []byte, int, error) {
				path := args[len(args)-1]
				staged := path != data && path != overlay
				if filepath.Dir(path) != dir || (args[0] != "info" && !staged) {
					t.Fatalf("unexpected disk command %v", args)
				}
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				switch args[0] {
				case "info":
					v := emudisk.QemuImgInfoResult{Format: "qcow2", VirtualSize: int64(len(raw)), BackingFilenameFmt: "raw", BackingFilename: string(b)}
					if path == data {
						v.BackingFilename = spec.DataDisk[0]
						if mode == "wrong data" {
							v.BackingFilename = "elsewhere.img"
						}
					} else if mode == "snapshots" {
						v.Snapshots = []json.RawMessage{json.RawMessage("{}")}
					} else if mode == "bad format" {
						v.BackingFilenameFmt = "qcow2"
					} else if staged && mode == "changed copy" {
						v.VirtualSize++
					}
					var result any = v
					if slices.Contains(args, "--backing-chain") {
						if mode == "wrong chain" {
							v.BackingFilename = "other.img"
						}
						result = []emudisk.QemuImgInfoResult{v, {Format: "raw", VirtualSize: int64(len(raw))}}
					}
					out, err := json.Marshal(result)
					return out, nil, 0, err
				case "rebase":
					if !slices.Equal(args[1:len(args)-1], []string{"-u", "-f", "qcow2", "-F", "raw", "-b", rel}) || string(b) != former {
						t.Fatalf("unexpected rebase: %v", args)
					}
					rebases++
					if mode == "rebase failure" {
						return nil, nil, 0, errors.New("interrupted rebase")
					}
					return nil, nil, 0, os.WriteFile(path, []byte(rel), 0600)
				case "check":
					if mode == "check failure" {
						return nil, []byte("invalid disk"), 2, nil
					}
					if mode == "canceled" {
						cancel()
					}
					return nil, nil, 0, nil
				}
				t.Fatalf("unexpected command: %v", args)
				return nil, nil, 1, nil
			}
			iniBefore, dataBefore := fileHash(t, ini), fileHash(t, data)
			prepare := func() error { return m.prepareKeyOverlay(ctx, in, spec, key, created) }
			err = prepare()
			success := created || mode == "moved" || mode == "manual confirmed"
			if (err == nil) != success {
				t.Fatalf("prepared=%t, err=%v", success, err)
			}
			if strings.Contains(mode, "missing data") && !strings.Contains(err.Error(), filepath.Base(dataBase)) {
				t.Fatalf("missing data file not identified: %v", err)
			}
			if fileHash(t, ini) != iniBefore || fileHash(t, data) != dataBefore {
				t.Fatal("key preparation touched registration or user data")
			}
			want, backupCount := former, 0
			if success {
				want = rel
				if !created {
					backupCount = 1
				}
				// A failed registration write after a successful disk repair
				// must be retryable without another rebase or backup.
				if err := prepare(); err != nil || rebases != 1 {
					t.Fatalf("second pass: %v, %d rebases", err, rebases)
				}
				if changed, err := avd.RepairMovedRegistration(m.Root, i); err != nil || changed != (mode == "moved") {
					t.Fatalf("registration: %t, %v", changed, err)
				}
			} else if !slices.Contains([]string{"rebase failure", "wrong chain", "check failure", "canceled"}, mode) && rebases != 0 {
				t.Fatalf("called rebase before validation: %d", rebases)
			}
			if got, err := os.ReadFile(overlay); err != nil || !bytes.Equal(got, []byte(want)) {
				t.Fatalf("disk %q, expected %q: %v", got, want, err)
			}
			backups, _ := filepath.Glob(filepath.Join(dir, emudisk.KeyBackupPrefix+"*.bak"))
			if len(backups) != backupCount {
				t.Fatalf("backups %v, expected %d", backups, backupCount)
			}
			for _, path := range backups {
				if b, err := os.ReadFile(path); err != nil || string(b) != former || !m.cloneFiles().Skips(filepath.Base(path), false) {
					t.Fatalf("backup lost or would be cloned: %s", path)
				}
			}
			if files, _ := filepath.Glob(filepath.Join(dir, ".modavd-key-*.tmp")); len(files) > 0 {
				t.Fatalf("abandoned staging files: %v", files)
			}
		})
	}
}
