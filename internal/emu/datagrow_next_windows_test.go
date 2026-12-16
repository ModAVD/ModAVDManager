// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
//go:build windows

package emu

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
)

func TestE12Modes(t *testing.T) {
	m, _ := opsTestManager(t)
	n := 16
	in := nextBootInstance(t, m, CreateRequest{DataPartitionGB: &n})
	i := in.Index
	m.applyAutoDisk(i)
	if configuredGB(t, m, i) != n || diskMode(m, i) != avd.DataDiskManual {
		t.Fatal("manual disk changed")
	}
	to := 32
	if _, err := m.Update(t.Context(), i, UpdateRequest{DataPartitionGB: &to}); err != nil || configuredGB(t, m, i) != to {
		t.Fatalf("manual grow: %v", err)
	}
	if _, err := m.Update(t.Context(), i, UpdateRequest{DataPartitionGB: &n}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("shrink: %v", err)
	}
	if err := os.WriteFile(instsettings.Path(in.Dir), []byte("[guest]\nnext_kernelsu = \"off\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Update(t.Context(), i, UpdateRequest{DataDiskAuto: true}); errs.CodeOf(err) != errs.Unsupported || configuredGB(t, m, i) != to || diskMode(m, i) != avd.DataDiskManual {
		t.Fatalf("root disabled: %v", err)
	}
	if err := os.WriteFile(instsettings.Path(in.Dir), []byte("[guest]\nnext_kernelsu = \"on\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{avd.DataDiskModeKey: jsonord.NewString(avd.DataDiskAuto)}); err != nil {
		t.Fatal(err)
	}
	m.applyAutoDisk(i)
	if configuredGB(t, m, i) != avd.AutoDataPartitionGB || diskMode(m, i) != avd.DataDiskAuto {
		t.Fatal("automatic disk did not grow")
	}
}

// The fake SDK answers the real qemu-img argument vector with small test
// files only. In particular only the disposable copy may be resized.
func TestE12HostGrowth(t *testing.T) {
	spec, _ := engine.For(engine.Next)
	for _, fault := range []string{"grow", "resize", "unchanged", "different", "corrupt", "wrongPath", "internal", "space", "missing"} {
		t.Run(fault, func(t *testing.T) {
			m, i, log := nextDiskManager(t)
			ctx := t.Context()
			in, err := avd.Get(m.Root, i)
			if err != nil {
				t.Fatal(err)
			}
			in.Config.Set("image.sysdir.1", spec.ImageSysdir)
			in.Config.Set("disk.dataPartition.size", "32G")
			if err := avd.WriteIni(avd.ConfigPath(m.Root, i), in.Config); err != nil {
				t.Fatal(err)
			}
			configure := func(name string) {
				t.Helper()
				req, err := json.Marshal(nextDiskFakeRequest{Log: log, CompactCase: name})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(os.Getenv(nextDiskFakeEnv), req, 0600); err != nil {
					t.Fatal(err)
				}
			}
			configure(fault)
			withVar(t, &volumeFileSystem, func(string) (string, error) { return "NTFS", nil })
			withVar(t, &hostDiskFree, func(string) (uint64, error) {
				if fault == "space" {
					return 1, nil
				}
				return 500 << 30, nil
			})
			path := filepath.Join(in.Dir, spec.DataDiskOverlay())
			backing := filepath.Join(in.Dir, spec.DataDiskBacking())
			scratch := filepath.Join(in.Dir, "userdata.cmp")
			read := func(p string) []byte {
				t.Helper()
				b, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			if err := m.prepareNextDataDisk(ctx, i, spec); err != nil {
				t.Fatalf("first boot: %v", err)
			}
			if _, err := os.Stat(log); !os.IsNotExist(err) {
				t.Fatal("ran a tool at first creation")
			}
			if fault != "missing" {
				if err := os.WriteFile(backing, []byte("original raw"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			writeQcow2TestImage(t, path, 16<<30, 16)
			original := read(path)
			err = m.prepareNextDataDisk(ctx, i, spec)
			if fault == "grow" {
				if err != nil {
					t.Fatal(err)
				}
				h, err := readQcow2Header(path)
				if err != nil || h.VirtualSize != 32<<30 {
					t.Fatalf("after growth: %+v %v", h, err)
				}
				steps := string(read(log))
				if !strings.Contains(steps, "resize -f qcow2 "+scratch+" 34359738368") ||
					!strings.Contains(steps, "compare "+path+" "+scratch) || !strings.Contains(steps, "info --backing-chain --output=json "+scratch) {
					t.Fatalf("unchecked resize: %q", steps)
				}
				if err := m.prepareNextDataDisk(ctx, i, spec); err != nil || string(read(log)) != steps {
					t.Fatalf("not idempotent: %v", err)
				}
				configure("success")
				if _, err := m.DiskCompact(ctx, i); err != nil {
					t.Fatal(err)
				}
				h, err = readQcow2Header(path)
				if err != nil || h.VirtualSize != 32<<30 || !cloneSkipped("userdata.cmp", false) || cloneSkipped(spec.DataDiskOverlay(), false) {
					t.Fatalf("compact/clone after growth: %+v %v", h, err)
				}
			} else if err == nil || !bytes.Equal(original, read(path)) {
				t.Fatalf("failure replaced original: %v", err)
			}
			if _, err := os.Lstat(scratch); !os.IsNotExist(err) {
				t.Fatalf("scratch remained: %v", err)
			}
			if fault != "missing" && string(read(backing)) != "original raw" {
				t.Fatal("raw disk touched")
			}
		})
	}
}

func TestE12MountedData(t *testing.T) {
	for _, mode := range []string{"grow", "already", "refused", "partial", "changed", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			// Client.Shell checks that the private server exists even when
			// Exec is replaced. Use the test binary's loopback stub.
			r, _ := portPlanRoot(t)
			noQemuProcesses(t)
			m := New(r, nil)
			n := 32
			in := nextBootInstance(t, m, CreateRequest{DataPartitionGB: &n})
			reads, resizes := 0, 0
			m.ADB.Exec = func(_ context.Context, args []string, out, _ io.Writer) int {
				cmd := args[len(args)-1]
				if !strings.Contains(cmd, nextDataMount) {
					t.Fatalf("unverified mount: %s", cmd)
				}
				if strings.Contains(cmd, "resize2fs ") {
					if !strings.Contains(cmd, `[ "$d" = "/dev/block/dm-51" ] && resize2fs /dev/block/dm-51 `) {
						t.Fatal(cmd)
					}
					resizes++
					if mode == "partial" {
						return 1
					}
					return 0
				}
				reads++
				dev := "/dev/block/dm-51"
				if mode == "changed" && reads > 1 {
					dev = "/dev/block/dm-52"
				}
				blocks := 16 << 18
				if mode == "already" || resizes > 0 && mode != "partial" {
					blocks = 32 << 18
				}
				if mode == "invalid" {
					blocks = 64 << 18
				}
				fmt.Fprintf(out, "dev: %s\ndevice: 34359738368\nBlock count: %d\nBlock size: 4096\nstatfs: 4096 %d 800000\n", dev, blocks, blocks)
				if mode == "refused" {
					return 1
				}
				return 0
			}
			m.checkDataSpace(t.Context(), in.Index)
			rec, ok := readDataSpace(m.Root.InstanceMeta(in.Index))
			wantResize := mode == "grow" || mode == "partial" || mode == "changed"
			wantRecord := mode == "grow" || mode == "partial" || mode == "already"
			if reads != 1+resizes || resizes > 1 || (resizes == 1) != wantResize || ok != wantRecord || ok && (rec.SizeGB != 32 || rec.FSBehind != (mode == "partial") || mode != "partial" && rec.TotalBytes != 32<<30) {
				t.Fatalf("reads=%d resize=%d record=%+v ok=%v", reads, resizes, rec, ok)
			}
			// A live import may not spend the configured 32 GB when df did not confirm it.
			noDF := (&scriptedGuest{reply: func(string) (string, error) { return "", nil }}).device()
			if _, _, err := m.targetDataFree(t.Context(), in, &noDF); errs.CodeOf(err) != errs.PrecheckFailed {
				t.Fatalf("df fallback: %v", err)
			}
		})
	}
}
