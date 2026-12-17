// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
//go:build windows

package emu

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/testutil"
)

func e12Fixture(t *testing.T, path, backing string) {
	t.Helper()
	back := make([]byte, 4096)
	binary.LittleEndian.PutUint16(back[0x438:], 0xef53)
	if err := os.WriteFile(backing, back, 0600); err != nil {
		t.Fatal(err)
	}
	writeQcow2TestImage(t, path, 16<<30, 16)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(backing)
	binary.BigEndian.PutUint64(b[8:], 256)
	binary.BigEndian.PutUint32(b[16:], uint32(len(name)))
	copy(b[256:], name)
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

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
	for _, fault := range []string{"grow", "resize", "unchanged", "different", "corrupt", "wrongPath", "internal", "space", "exfat", "memory", "missing", "damaged", "exit2"} {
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
			withVar(t, &volumeFileSystem, func(string) (string, error) {
				if fault == "exfat" {
					return "exFAT", nil
				}
				mid := nextGrowthStatus(in, m.Root.InstanceMeta(i), true, 16<<30)
				if mid == nil || mid.State != "growing" {
					t.Fatalf("no in-progress state: %+v", mid)
				}
				return "NTFS", nil
			})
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
			e12Fixture(t, path, backing)
			if fault == "missing" {
				if err := os.Remove(backing); err != nil {
					t.Fatal(err)
				}
			}
			if fault == "memory" {
				snapshot := filepath.Join(in.Dir, "snapshots")
				if err := os.Mkdir(snapshot, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(snapshot, "previous"), []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			original := sha256.Sum256(read(path))
			var rawHash [32]byte
			if fault != "missing" {
				rawHash = sha256.Sum256(read(backing))
			}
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
				withVar(t, &volumeFileSystem, func(string) (string, error) { return "NTFS", nil })
				if _, err := m.DiskCompact(ctx, i); err != nil {
					t.Fatal(err)
				}
				h, err = readQcow2Header(path)
				if err != nil || h.VirtualSize != 32<<30 || !cloneSkipped("userdata.cmp", false) || cloneSkipped(spec.DataDiskOverlay(), false) {
					t.Fatalf("compact/clone after growth: %+v %v", h, err)
				}
			} else {
				if sha256.Sum256(read(path)) != original {
					t.Fatalf("failure changed original: %v", err)
				}
				if fault == "missing" || fault == "damaged" || fault == "exit2" {
					if err == nil {
						t.Fatal("broken backing should not be handed to the launcher")
					}
				} else {
					if err != nil {
						t.Fatalf("fallback should not block launch: %v", err)
					}
					after, err := m.Info(ctx, i)
					if err != nil {
						t.Fatal(err)
					}
					state := after.DataGrowth
					if state == nil || state.State != "pending" || state.TargetGB != 32 || state.ActualBytes != 16<<30 ||
						state.Advice == "" || strings.Contains(state.Advice, "整理") {
						t.Fatalf("pending grow status: %+v", state)
					}
					if fault == "internal" && !strings.Contains(state.Advice, "内部快照") ||
						fault == "space" && !strings.Contains(state.Advice, "宿主空间") {
						t.Fatalf("wrong pending reason: %s", state.Advice)
					}
				}
			}
			if _, err := os.Lstat(scratch); !os.IsNotExist(err) {
				t.Fatalf("scratch remained: %v", err)
			}
			if fault != "missing" && sha256.Sum256(read(backing)) != rawHash {
				t.Fatal("raw disk touched")
			}
		})
	}
}

func TestE12SetPreflight(t *testing.T) {
	for _, fault := range []string{"space", "internal", "exfat", "grow"} {
		t.Run(fault, func(t *testing.T) {
			m, i, log := nextDiskManager(t)
			spec, _ := engine.For(engine.Next)
			in, err := avd.Get(m.Root, i)
			if err != nil {
				t.Fatal(err)
			}
			in.Config.Set("image.sysdir.1", spec.ImageSysdir)
			in.Config.Set("disk.dataPartition.size", "16G")
			cfgPath := avd.ConfigPath(m.Root, i)
			if err := avd.WriteIni(cfgPath, in.Config); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(in.Dir, spec.DataDiskOverlay())
			backing := filepath.Join(in.Dir, spec.DataDiskBacking())
			e12Fixture(t, path, backing)
			req, err := json.Marshal(nextDiskFakeRequest{Log: log, CompactCase: fault})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(os.Getenv(nextDiskFakeEnv), req, 0600); err != nil {
				t.Fatal(err)
			}
			withVar(t, &volumeFileSystem, func(string) (string, error) {
				if fault == "exfat" {
					return "exFAT", nil
				}
				return "NTFS", nil
			})
			withVar(t, &hostDiskFree, func(string) (uint64, error) {
				if fault == "space" {
					return 1, nil
				}
				return 500 << 30, nil
			})
			read := func(p string) []byte {
				t.Helper()
				b, e := os.ReadFile(p)
				if e != nil {
					t.Fatal(e)
				}
				return b
			}
			cfg, meta, layer, raw := read(cfgPath), read(m.Root.MetadataPath()), sha256.Sum256(read(path)), sha256.Sum256(read(backing))
			gb := 32
			for _, update := range []UpdateRequest{{DataPartitionGB: &gb}, {DataDiskAuto: true}} {
				_, err := m.Update(t.Context(), i, update)
				if fault == "grow" {
					if err != nil {
						t.Fatal(err)
					}
					continue
				}
				if err == nil || strings.Contains(err.Error(), "整理") || !bytes.Equal(cfg, read(cfgPath)) || !bytes.Equal(meta, read(m.Root.MetadataPath())) {
					t.Fatalf("bad rejection or settings written: %v", err)
				}
			}
			if sha256.Sum256(read(path)) != layer || sha256.Sum256(read(backing)) != raw {
				t.Fatal("set touched a disk")
			}
			if _, err := os.Stat(filepath.Join(in.Dir, "userdata.cmp")); !os.IsNotExist(err) {
				t.Fatal("set left a staged file")
			}
			if fault == "grow" {
				// Cancel a pending target without shrinking the actual disk.
				gb = 16
				if _, err := m.Update(t.Context(), i, UpdateRequest{DataPartitionGB: &gb}); err != nil || configuredGB(t, m, i) != gb {
					t.Fatalf("cannot clear pending target: %v", err)
				}
			}
		})
	}
}

func TestE12InterruptedCopyBudget(t *testing.T) {
	for _, mode := range []string{"owned", "unrecognized", "linked"} {
		t.Run(mode, func(t *testing.T) {
			m, i, log := nextDiskManager(t)
			spec, _ := engine.For(engine.Next)
			in, err := avd.Get(m.Root, i)
			if err != nil {
				t.Fatal(err)
			}
			in.Config.Set("image.sysdir.1", spec.ImageSysdir)
			in.Config.Set("disk.dataPartition.size", "32G")
			if err := avd.WriteIni(avd.ConfigPath(m.Root, i), in.Config); err != nil {
				t.Fatal(err)
			}
			top := filepath.Join(in.Dir, spec.DataDiskOverlay())
			raw := filepath.Join(in.Dir, spec.DataDiskBacking())
			tmp := filepath.Join(in.Dir, "userdata.cmp")
			e12Fixture(t, top, raw)
			read := func(path string) []byte {
				t.Helper()
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			original, backing := sha256.Sum256(read(top)), sha256.Sum256(read(raw))
			switch mode {
			case "owned":
				err = os.WriteFile(tmp, read(top), 0o600)
			case "unrecognized":
				err = os.WriteFile(tmp, []byte("unknown; keep it"), 0o600)
			case "linked":
				other := filepath.Join(in.Dir, "synthetic-copy")
				if err = os.WriteFile(other, read(top), 0o600); err == nil {
					err = os.Link(other, tmp)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			old := sha256.Sum256(read(tmp))
			req, err := json.Marshal(nextDiskFakeRequest{Log: log, CompactCase: "grow"})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(os.Getenv(nextDiskFakeEnv), req, 0o600); err != nil {
				t.Fatal(err)
			}
			withVar(t, &volumeFileSystem, func(string) (string, error) { return "NTFS", nil })
			reads, sawPresent := 0, false
			free := uint64(1)
			withVar(t, &hostDiskFree, func(string) (uint64, error) {
				reads++
				if _, err := os.Lstat(tmp); err == nil {
					sawPresent = true
					return free, nil
				}
				return 500 << 30, nil
			})
			gb := 32
			if _, err := m.Update(t.Context(), i, UpdateRequest{DataPartitionGB: &gb}); errs.CodeOf(err) != errs.PrecheckFailed ||
				reads != 1 || !sawPresent || sha256.Sum256(read(tmp)) != old {
				t.Fatalf("check-only was not read-only: %v, reads=%d present=%v", err, reads, sawPresent)
			}
			// A single allocated cluster in the fake's report. An intact
			// interrupted copy can cover this shortfall, but not a link or
			// a file we do not recognize; set must not delete any of them.
			need, err := compactRequiredSpace(1 << 16)
			if err != nil {
				t.Fatal(err)
			}
			free = uint64(need - 1)
			_, err = m.Update(t.Context(), i, UpdateRequest{DataPartitionGB: &gb})
			if (err == nil) != (mode == "owned") || sha256.Sum256(read(tmp)) != old {
				t.Fatalf("check-only charged the wrong files or touched the copy: %v", err)
			}
			reads, sawPresent = 0, false
			if err := m.prepareNextDataDisk(t.Context(), i, spec); err != nil {
				t.Fatalf("ordinary failure must preserve startup: %v", err)
			}
			if mode == "owned" {
				h, err := readQcow2Header(top)
				if reads != 1 || sawPresent || err != nil || h.VirtualSize != 32<<30 {
					t.Fatalf("did not free the copy before the space check: reads=%d present=%v header=%+v err=%v",
						reads, sawPresent, h, err)
				}
				if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
					t.Fatal("fresh staging file remained")
				}
			} else if sha256.Sum256(read(tmp)) != old || sha256.Sum256(read(top)) != original {
				t.Fatal("unrecognized or linked temp changed the original or was removed")
			}
			if sha256.Sum256(read(raw)) != backing {
				t.Fatal("raw backing was changed")
			}
		})
	}
}

func TestE12ManagedGrowthDirectory(t *testing.T) {
	parent := testutil.TempDir(t)
	dir := filepath.Join(parent, "ordinary-long-name", "mas_3.avd")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if !trustedNextGrowthDir(dir, dir) || trustedNextGrowthDir(dir, filepath.Join(parent, "another")) ||
		trustedNextGrowthDir(filepath.Join(dir, "missing"), filepath.Join(dir, "missing")) {
		t.Fatal("ordinary directory and lexical scope are not distinguished")
	}
	t.Run("short name", func(t *testing.T) {
		p, err := syscall.UTF16PtrFromString(dir)
		if err != nil {
			t.Fatal(err)
		}
		var buf [32768]uint16
		n, err := syscall.GetShortPathName(p, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 || int(n) >= len(buf) {
			t.Fatalf("GetShortPathName: %d, %v", n, err)
		}
		alias := syscall.UTF16ToString(buf[:n])
		if strings.EqualFold(alias, dir) {
			t.Skip("test volume does not create 8.3 names")
		}
		resolved, err := filepath.EvalSymlinks(alias)
		if err != nil || strings.EqualFold(resolved, alias) || !trustedNextGrowthDir(alias, alias) {
			t.Fatalf("ordinary NTFS alias must not be confused with a link: EvalSymlinks=%v", err)
		}
	})
	t.Run("linked ancestor", func(t *testing.T) {
		alias := filepath.Join(parent, "alias")
		if err := os.Symlink(filepath.Dir(dir), alias); err != nil {
			t.Skipf("directory symlink unavailable: %v", err)
		}
		child := filepath.Join(alias, filepath.Base(dir))
		if trustedNextGrowthDir(child, child) {
			t.Fatal("linked ancestor accepted as an owned AVD directory")
		}
	})
}

// Exercise the real call site under the start lock. Keep the disk below
// the floor even after reclaim: the fake SDK must never reach launch.
func TestE12PrepareLaunchReclaimsBeforeSpaceCheck(t *testing.T) {
	spec, _ := engine.For(engine.Next)
	for _, mode := range []string{"play", "legacy", "off"} {
		t.Run(mode, func(t *testing.T) {
			m, i, _ := nextDiskManager(t)
			in, err := avd.Get(m.Root, i)
			if err != nil {
				t.Fatal(err)
			}
			writeNextEngine(t, m.Root, spec)
			writeTestFile(t, filepath.Join(m.Root.RuntimeSDK(), "platform-tools", "adb.exe"), "MZ")
			for _, name := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
				writeTestFile(t, filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir, name), "x")
			}
			image := spec.ImageSysdir
			settings := instsettings.Settings{}
			if mode == "legacy" {
				image = strings.Replace(image, "google_apis_playstore", "google_apis", 1)
			}
			if mode == "off" {
				settings.NextKernelSU = "off"
			}
			in.Config.Set("image.sysdir.1", image)
			top := filepath.Join(in.Dir, spec.DataDiskOverlay())
			e12Fixture(t, top, filepath.Join(in.Dir, spec.DataDiskBacking()))
			tmp := compactTempPath(in, spec)
			b, err := os.ReadFile(top)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(tmp, b, 0600); err != nil {
				t.Fatal(err)
			}
			probes := 0
			// A Play image reclaims the owned scratch before the space check even with KernelSU off; the
			// non-Play image keeps it.
			reclaimed := mode == "play" || mode == "off"
			withVar(t, &hostDiskFree, func(string) (uint64, error) {
				probes++
				if _, err := os.Lstat(tmp); os.IsNotExist(err) != reclaimed {
					t.Fatalf("scratch at launch-space probe: %v", err)
				}
				return 1, nil
			})
			lock, err := m.lock(t.Context(), i, "start", startLockWait, "test")
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Unlock()
			if _, err := m.prepareLaunch(t.Context(), in, settings, false); err == nil || probes != 1 {
				t.Fatalf("launch must stop at host checks: err=%v, disk probes=%d", err, probes)
			}
		})
	}
}

func TestE12ColdLaunchSpaceAfterInterruptedCopy(t *testing.T) {
	spec, _ := engine.For(engine.Next)
	for _, mode := range []string{"owned", "owned-ksu-off", "unknown", "linked", "missing-original"} {
		t.Run(mode, func(t *testing.T) {
			m, i, _ := nextDiskManager(t)
			in, err := avd.Get(m.Root, i)
			if err != nil {
				t.Fatal(err)
			}
			in.Config.Set("image.sysdir.1", spec.ImageSysdir)
			if mode == "owned-ksu-off" {
				if err := os.WriteFile(instsettings.Path(in.Dir), []byte("[guest]\nnext_kernelsu = \"off\"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			top := filepath.Join(in.Dir, spec.DataDiskOverlay())
			raw := filepath.Join(in.Dir, spec.DataDiskBacking())
			tmp := filepath.Join(in.Dir, "userdata.cmp")
			e12Fixture(t, top, raw)
			sum := func(path string) [32]byte {
				t.Helper()
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return sha256.Sum256(b)
			}
			original, backing := sum(top), sum(raw)
			prior, err := os.ReadFile(top)
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "unknown":
				err = os.WriteFile(tmp, []byte("unrelated"), 0600)
			case "linked":
				err = os.Link(top, tmp)
			default:
				err = os.WriteFile(tmp, prior, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			staged := sum(tmp)
			if mode == "missing-original" {
				if err := os.Remove(top); err != nil {
					t.Fatal(err)
				}
			}
			probes := 0
			withVar(t, &hostDiskFree, func(path string) (uint64, error) {
				probes++
				if filepath.Clean(path) != m.Root.AvdHome() {
					t.Fatalf("unexpected volume probe: %q", path)
				}
				if _, err := os.Lstat(tmp); os.IsNotExist(err) {
					return uint64(minFreeDiskGBToBoot) << 30, nil
				}
				return (uint64(minFreeDiskGBToBoot) << 30) - 1, nil
			})
			if got := m.diskItemNow(); got.OK == nil || *got.OK || sum(tmp) != staged {
				t.Fatalf("standalone precheck must remain read-only and below the floor: %+v", got)
			}
			lock, err := m.lock(t.Context(), i, "start", startLockWait, "test")
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Unlock()
			got := m.launchDiskItem(in, spec)
			owned := mode == "owned" || mode == "owned-ksu-off"
			if probes != 2 || got.OK == nil || *got.OK != owned {
				t.Fatalf("wrong launch-space decision: %+v, reads=%d", got, probes)
			}
			if owned {
				if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
					t.Fatalf("verified stale copy was not removed: %v", err)
				}
			} else if sum(tmp) != staged {
				t.Fatal("unverified staged file changed")
			}
			if mode != "missing-original" && sum(top) != original || sum(raw) != backing {
				t.Fatal("launch-space check changed the original disk pair")
			}
		})
	}
}

func TestE12KnownGuestLimitBootLog(t *testing.T) {
	r, _ := portPlanRoot(t)
	noQemuProcesses(t)
	var logs bytes.Buffer
	m := New(r, logx.New(logx.TextSink(&logs, logx.Info)))
	target := 32
	in := nextBootInstance(t, m, CreateRequest{DataPartitionGB: &target})
	writeQcow2TestImage(t, filepath.Join(in.Dir, "userdata.img.qcow2"), 32<<30, 16)

	reads, resizes := 0, 0
	m.ADB.Exec = func(_ context.Context, args []string, out, _ io.Writer) int {
		cmd := args[len(args)-1]
		if !strings.Contains(cmd, nextDataMount) {
			t.Fatalf("unexpected guest command: %s", cmd)
		}
		if strings.Contains(cmd, "resize2fs ") {
			resizes++
			fmt.Fprintln(out, e12Invalid)
			return 1
		}
		reads++
		blocks, geometry := int64(4194304), ""
		if resizes > 0 {
			blocks, geometry = 7962624, e12Geometry
		}
		fmt.Fprintf(out, "dev: /dev/block/dm-6\ndevice: %d\nBlock count: %d\nBlock size: 4096\n%sstatfs: 4096 %d 3700000\n",
			int64(32)<<30, blocks, geometry, blocks)
		return 0
	}

	m.checkDataSpace(t.Context(), in.Index)
	d := nextGrowthStatus(in, m.Root.InstanceMeta(in.Index), false, 32<<30)
	if resizes != 1 || reads != 2 || d == nil || d.State != guestLimited || d.GuestLimitBytes != 32614907904 ||
		d.DeviceBytes != 32<<30 || strings.Contains(logs.String(), "跳过这次在线扩容") {
		t.Fatalf("first boot did not record the real limitation: reads=%d resizes=%d state=%+v log=%q", reads, resizes, d, logs.String())
	}
	logs.Reset()
	m.checkDataSpace(t.Context(), in.Index)
	rec, ok := readDataSpace(m.Root.InstanceMeta(in.Index))
	log := logs.String()
	if resizes != 1 || reads != 3 || !ok || !rec.FSBehind || rec.TotalBytes != 32614907904 ||
		strings.Count(log, "跳过这次在线扩容") != 1 || !strings.Contains(log, "30.375 GiB") || strings.Contains(log, "resize2fs") {
		t.Fatalf("next boot retried or did not explain the skip: reads=%d resizes=%d rec=%+v log=%q", reads, resizes, rec, log)
	}
}

func TestE12MountedData(t *testing.T) {
	for _, mode := range []string{"grow", "already", "refused", "partial", "changed", "invalid", "pending"} {
		t.Run(mode, func(t *testing.T) {
			// Client.Shell checks that the private server exists even when
			// Exec is replaced. Use the test binary's loopback stub.
			r, _ := portPlanRoot(t)
			noQemuProcesses(t)
			m := New(r, nil)
			n := 32
			in := nextBootInstance(t, m, CreateRequest{DataPartitionGB: &n})
			if mode == "pending" {
				writeQcow2TestImage(t, filepath.Join(in.Dir, "userdata.img.qcow2"), 16<<30, 16)
			}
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
				device := int64(32 << 30)
				if mode == "pending" {
					device = 16 << 30
					blocks = 15 << 18
				}
				fmt.Fprintf(out, "dev: %s\ndevice: %d\nBlock count: %d\nBlock size: 4096\nstatfs: 4096 %d 800000\n", dev, device, blocks, blocks)
				if mode == "refused" {
					return 1
				}
				return 0
			}
			m.checkDataSpace(t.Context(), in.Index)
			rec, ok := readDataSpace(m.Root.InstanceMeta(in.Index))
			wantResize := mode == "grow" || mode == "partial" || mode == "changed"
			wantRecord := mode == "grow" || mode == "partial" || mode == "already" || mode == "pending"
			wantSize, wantTotal := 32, int64(32<<30)
			if mode == "partial" {
				wantTotal = 16 << 30
			}
			if mode == "pending" {
				wantSize, wantTotal = 16, 15<<30
			}
			if reads != 1+resizes || resizes > 1 || (resizes == 1) != wantResize || ok != wantRecord ||
				ok && (rec.SizeGB != wantSize || rec.FSBehind != (mode == "partial") || rec.TotalBytes != wantTotal) {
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
