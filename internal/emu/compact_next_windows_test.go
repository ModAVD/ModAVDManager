//go:build windows

package emu

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/win"
)

// The shared SDK executable is a copy of the test binary (nextDiskManager).
// Leave allocation unknown to exercise convert even on a tiny fixture.
func nextCompactChild(fault string, args []string) int {
	out := json.NewEncoder(os.Stdout)
	path := args[len(args)-1]
	tmp := filepath.Base(path) == "userdata.cmp"
	switch args[0] {
	case "info":
		top := qemuImgInfoResult{Format: "qcow2", BackingFilename: "userdata.img", BackingFilenameFmt: "raw"}
		if hdr, err := readQcow2Header(path); err == nil {
			top.VirtualSize = hdr.VirtualSize
		}
		if !tmp {
			switch fault {
			case "noBacking":
				top.BackingFilename = ""
			case "noFormat":
				top.BackingFilenameFmt = ""
			case "wrongPath":
				top.BackingFilename = filepath.Join("other", "userdata.img")
			case "wrongFormat":
				top.BackingFilenameFmt = "qcow2"
			case "internal":
				top.Snapshots = []json.RawMessage{json.RawMessage("{}")}
			}
			out.Encode(top)
			return 0
		}
		raw := qemuImgInfoResult{Format: "raw"}
		switch fault {
		case "chainError":
			return 7
		case "badJSON":
			// A type error can still leave a complete-looking chain in the decoder.
			fmt.Print(`[{"format":"qcow2","backing-filename":"userdata.img","backing-filename-format":"raw","virtual-size":"bad"},{"format":"raw"}]`)
			return 0
		case "longChain":
			out.Encode([]qemuImgInfoResult{top, raw, raw})
			return 0
		case "shortChain":
			out.Encode([]qemuImgInfoResult{top})
			return 0
		case "absolute":
			top.BackingFilename = filepath.Join(filepath.Dir(path), "userdata.img")
		case "layer":
			top.Format = "raw"
		case "declared":
			top.BackingFilenameFmt = "qcow2"
		case "resolved":
			raw.Format = "qcow2"
		}
		out.Encode([]qemuImgInfoResult{top, raw})
	case "check":
		switch {
		case tmp && fault == "corrupt", !tmp && fault == "damaged":
			fmt.Print(`{"corruptions":1}`)
		case tmp && fault == "checkErrors", !tmp && fault == "sourceErrors":
			fmt.Print(`{"check-errors":1}`)
		case tmp && fault == "exit3", !tmp && fault == "exit2":
			fmt.Print(`{"check-errors":0}`)
			if tmp {
				return 3
			}
			return 2
		case fault == "skip", fault == "grow":
			fmt.Print(`{"allocated-clusters":1}`)
		default:
			fmt.Print(`{"check-errors":0}`)
		}
	case "convert":
		b, err := os.ReadFile(args[len(args)-2])
		if !tmp || err != nil || len(b) < 4096 || os.WriteFile(path, b[:4096], 0600) != nil {
			return 94
		}
		if fault == "convert" {
			return 7
		}
	case "resize":
		if len(args) != 5 || args[1] != "-f" || args[2] != "qcow2" || filepath.Base(args[3]) != "userdata.cmp" {
			return 95
		}
		if fault == "resize" {
			return 7
		}
		if fault == "unchanged" {
			return 0
		}
		virtual, err := strconv.ParseUint(args[4], 10, 64)
		if err != nil {
			return 96
		}
		b, err := os.ReadFile(args[3])
		if err != nil || len(b) < 32 {
			return 97
		}
		binary.BigEndian.PutUint64(b[24:], virtual)
		if os.WriteFile(args[3], b, 0600) != nil {
			return 98
		}
	case "compare":
		if fault == "different" {
			return 1
		}
		if fault == "compareError" {
			return 2
		}
	default:
		return 93
	}
	return 0
}

func TestNextCompact(t *testing.T) {
	for _, tc := range []struct {
		name, want string
	}{
		{"success", ""}, {"skip", ""},
		{"running", "未关闭"}, {"busy", "正在启动"}, {"exfat", "NTFS"},
		{"hardlink", "硬链接"}, {"symlink", "重解析点"},
		{"noBacking", "没有 backing"}, {"noFormat", "读不到数据盘 backing"},
		{"missing", "同目录"}, {"wrongPath", "同目录"}, {"wrongFormat", "同目录"},
		{"internal", "内部快照"}, {"memory", "内存快照"}, {"space", "可用空间"},
		{"damaged", "先修复"}, {"sourceErrors", "先修复"}, {"exit2", "退出码 2"},
		{"convert", "convert 失败"}, {"corrupt", "放弃替换"}, {"checkErrors", "放弃替换"}, {"exit3", "退出码 3"},
		{"chainError", "info 失败"}, {"shortChain", "后备链"}, {"longChain", "后备链"}, {"badJSON", "后备链"}, {"absolute", "后备链"},
		{"layer", "后备链"}, {"declared", "后备链"}, {"resolved", "后备链"},
		{"different", "内容对不上"}, {"compareError", "compare 没跑完"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, i, log := nextDiskManager(t)
			dir := avd.Dir(m.Root, i)
			overlay := filepath.Join(dir, "userdata.img.qcow2")
			backing := filepath.Join(dir, "userdata.img")
			tmp := filepath.Join(dir, "userdata.cmp")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			read := func(path string) []byte {
				t.Helper()
				b, err := os.ReadFile(path)
				must(err)
				return b
			}
			req, err := json.Marshal(nextDiskFakeRequest{Log: log, CompactCase: tc.name})
			must(err)
			must(os.WriteFile(os.Getenv(nextDiskFakeEnv), req, 0600))
			if tc.name != "missing" {
				must(os.WriteFile(backing, []byte("raw disk"), 0600))
			}
			writeQcow2TestImage(t, overlay, 64<<30, 16)
			classic := filepath.Join(dir, userdataCompactTmp)
			must(os.WriteFile(classic, []byte("keep"), 0600))
			withVar(t, &volumeFileSystem, func(string) (string, error) {
				if tc.name == "exfat" {
					return "exFAT", nil
				}
				return "ReFS", nil
			})
			withVar(t, &hostDiskFree, func(path string) (uint64, error) {
				if path != dir {
					t.Fatal(path)
				}
				if tc.name == "space" {
					return 64 << 30, nil
				}
				return 500 << 30, nil
			})
			switch tc.name {
			case "busy":
				l, ok, err := win.TryLock(m.lockPath(i, "start"))
				if err != nil || !ok {
					t.Fatalf("lock: %v", err)
				}
				defer l.Unlock()
			case "running":
				qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{i: {PID: 4242}} }
			case "hardlink":
				must(os.Link(overlay, overlay+".alias"))
			case "symlink":
				must(os.Rename(overlay, overlay+".target"))
				err := os.Symlink(overlay+".target", overlay)
				if errors.Is(err, syscall.ERROR_PRIVILEGE_NOT_HELD) {
					t.Skip(err)
				}
				must(err)
			case "memory":
				must(os.MkdirAll(filepath.Join(dir, "snapshots", "saved"), 0700))
			}
			before := read(overlay)
			original, err := os.Lstat(overlay)
			must(err)
			res, err := m.DiskCompact(t.Context(), i)
			if tc.want != "" {
				if (tc.name == "running" || tc.name == "busy") && errs.CodeOf(err) != errs.Busy {
					t.Fatalf("want busy, got %v", err)
				}
				if err == nil || res != nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("want %q, got %+v %v", tc.want, res, err)
				}
			} else if err != nil || res == nil || res.Overlay != overlay || res.Skipped != (tc.name == "skip") {
				t.Fatalf("compact: %+v %v", res, err)
			}
			if tc.name == "success" {
				want := strings.Join([]string{
					"info --output=json " + overlay,
					"check --output=json " + overlay,
					"convert -O qcow2 -B userdata.img -o backing_fmt=raw " + overlay + " " + tmp,
					"check --output=json " + tmp,
					"info --backing-chain --output=json " + tmp,
					"compare " + overlay + " " + tmp,
				}, "\n")
				if got := strings.TrimSpace(string(read(log))); got != want || len(read(overlay)) != 4096 {
					t.Fatalf("unexpected rewrite: %s", got)
				}
			} else {
				current, err := os.Lstat(overlay)
				must(err)
				if !os.SameFile(original, current) || !bytes.Equal(before, read(overlay)) {
					t.Fatal("original changed")
				}
			}
			if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
				t.Fatalf("scratch left: %v", err)
			}
			if string(read(classic)) != "keep" || (tc.name != "missing" && string(read(backing)) != "raw disk") {
				t.Fatal("unrelated file changed")
			}
		})
	}
}
