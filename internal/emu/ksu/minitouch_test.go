package ksu

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/guestpatch"
)

func TestNextMinitouchSEPolicyScope(t *testing.T) {
	if NextModuleVersion < 12 {
		t.Fatalf("NextModuleVersion = %d, want >= 12", NextModuleVersion)
	}
	for _, want := range []string{
		"type " + NextTouchDeviceType + " dev_type\n",
		"allow system_server " + NextTouchDeviceType + " chr_file {",
		"allow inputflinger " + NextTouchDeviceType + " chr_file {",
		"allow shell " + NextTouchDeviceType + " chr_file { getattr ioctl lock map open read watch watch_reads write }\n",
	} {
		if !strings.Contains(NextSEPolicyRule, want) {
			t.Fatalf("NextSEPolicyRule missing %q", want)
		}
	}
	for _, forbidden := range []string{
		"allow shell input_device",
		"untrusted_app",
		"appdomain",
		"permissive",
		"mlstrustedobject",
	} {
		if strings.Contains(NextSEPolicyRule, forbidden) {
			t.Fatalf("NextSEPolicyRule unexpectedly contains %q", forbidden)
		}
	}
	if guestpatch.SHA256Hex([]byte(NextSEPolicyRule)) != NextSEPolicySHA256 {
		t.Fatal("NextSEPolicySHA256 mismatch")
	}
}

func TestNextMinitouchModulePayloadAndProbe(t *testing.T) {
	alias := []byte("alias")
	rec := LinkerAliasRecord{
		OrigSHA256: guestpatch.SHA256Hex([]byte("stock")),
		FixSHA256:  guestpatch.SHA256Hex(alias),
	}
	services := ServicePayload{
		Files: []ModuleFile{{Name: "boot-completed.sh", Data: []byte(NextBootCompleted)}},
		Sums:  map[string]string{"boot-completed.sh": guestpatch.SHA256Hex([]byte(NextBootCompleted))},
	}
	raw, err := NextModuleZip(rec, alias, nil, services, nil)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(data)
	}
	if files[NextSEPolicyFile] != NextSEPolicyRule {
		t.Fatalf("zip %s mismatch", NextSEPolicyFile)
	}
	post := files["post-fs-data.sh"]
	for _, want := range []string{
		contract.NextMinitouchBootArg,
		NextPrimaryTouchName,
		"u:object_r:" + NextTouchDeviceType + ":s0",
		"u:object_r:input_device:s0",
		"label_primary_touch",
		"multiple primary touch devices",
	} {
		if !strings.Contains(post, want) {
			t.Fatalf("post-fs-data.sh missing %q", want)
		}
	}
	// Primary touch setup must never relax DAC permissions on /dev/input nodes.
	for _, bad := range []string{"chmod", "chown"} {
		if strings.Contains(NextPrimaryTouch, bad) {
			t.Fatalf("NextPrimaryTouch must not call %s", bad)
		}
	}
	if !strings.Contains(NextModuleProbe, NextSEPolicyFile) {
		t.Fatal("NextModuleProbe does not hash sepolicy.rule")
	}

	probeOut := "installed\n" + files["module.prop"] +
		rec.FixSHA256 + "  linker64.alias\n" +
		NextSEPolicySHA256 + "  " + NextSEPolicyFile + "\n" +
		services.Sums["boot-completed.sh"] + "  boot-completed.sh\n"
	state, err := ReadNextModule(GuestIO{Shell: func(string, time.Duration) adb.Result {
		return adb.Result{Out: probeOut}
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !state.Matches(rec) || !state.NextBootMatches(rec, nil, services, nil, func() bool { return true }, true) {
		t.Fatalf("valid v12 module rejected: %+v", state)
	}

	// Tampered or missing sepolicy.rule must trigger module reinstall even at current versionCode.
	tampered := strings.Replace(probeOut, NextSEPolicySHA256, strings.Repeat("0", 64), 1)
	state, err = ReadNextModule(GuestIO{Shell: func(string, time.Duration) adb.Result {
		return adb.Result{Out: tampered}
	}})
	if err != nil || state.Matches(rec) || state.NextBootMatches(rec, nil, services, nil, func() bool { return true }, true) {
		t.Fatalf("tampered sepolicy.rule accepted: %+v %v", state, err)
	}

	missing := strings.Replace(probeOut, NextSEPolicySHA256+"  "+NextSEPolicyFile+"\n", "", 1)
	state, err = ReadNextModule(GuestIO{Shell: func(string, time.Duration) adb.Result {
		return adb.Result{Out: missing}
	}})
	if err != nil || state.Matches(rec) || state.NextBootMatches(rec, nil, services, nil, func() bool { return true }, true) {
		t.Fatalf("missing sepolicy.rule accepted: %+v %v", state, err)
	}
}

func TestNextPrimaryTouchScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	script := strings.NewReplacer(
		"/proc/cmdline", "./proc/cmdline",
		"/sys/class/input/event[0-9]*", "./sys/class/input/event[0-9]*",
		"/dev/input", "./dev/input",
		"[ ! -c \"$found\" ]", "[ ! -f \"$found\" ]",
		"/system/bin/ls", "labelof",
		"/dev/kmsg", "./kmsg",
	).Replace(NextPrimaryTouch)

	type tc struct {
		name         string
		cmdline      string
		events       map[string]string // eventN -> device name
		symlinkEv    string            // create /dev/input/<name> as symlink
		missingNode  string            // omit /dev/input/<name> file (sysfs-only)
		devInputLink bool              // make /dev/input itself a symlink
		initLabel    string
		lsFail       bool
		chconFail    bool
		staleAfter   bool
		wantChcon    string
		wantKmsgSub  string
		wantNoKmsg   bool
	}
	cases := []tc{
		{
			name:       "boot arg absent",
			cmdline:    "sysctl.vm.dirty_expire_centisecs=200",
			events:     map[string]string{"event3": NextPrimaryTouchName},
			initLabel:  "u:object_r:input_device:s0",
			wantNoKmsg: true,
		},
		{
			name:       "boot arg substring decoy",
			cmdline:    "modavd.minitouch=10 xmodavd.minitouch=1",
			events:     map[string]string{"event3": NextPrimaryTouchName},
			initLabel:  "u:object_r:input_device:s0",
			wantNoKmsg: true,
		},
		{
			name:         "dev input symlink skipped",
			cmdline:      contract.NextMinitouchBootArg,
			events:       map[string]string{"event3": NextPrimaryTouchName},
			devInputLink: true,
			initLabel:    "u:object_r:input_device:s0",
			wantNoKmsg:   true,
		},
		{
			name:    "single primary touch among secondary and keyboard",
			cmdline: "foo " + contract.NextMinitouchBootArg + " bar",
			events: map[string]string{
				"event0":  "Power Button",
				"event2":  "AT Translated Set 2 keyboard",
				"event3":  NextPrimaryTouchName,
				"event4":  "virtio_input_multi_touch_2",
				"event13": "virtio_input_multi_touch_11",
			},
			initLabel:   "u:object_r:input_device:s0",
			wantChcon:   "u:object_r:" + NextTouchDeviceType + ":s0 ./dev/input/event3",
			wantKmsgSub: "primary touch ./dev/input/event3 labeled for shell write",
		},
		{
			name:        "already relabeled is idempotent",
			cmdline:     contract.NextMinitouchBootArg,
			events:      map[string]string{"event3": NextPrimaryTouchName},
			initLabel:   "u:object_r:" + NextTouchDeviceType + ":s0",
			wantChcon:   "u:object_r:" + NextTouchDeviceType + ":s0 ./dev/input/event3",
			wantKmsgSub: "primary touch ./dev/input/event3 labeled for shell write",
		},
		{
			name:        "zero matches",
			cmdline:     contract.NextMinitouchBootArg,
			events:      map[string]string{"event0": "Power Button", "event4": "virtio_input_multi_touch_2"},
			initLabel:   "u:object_r:input_device:s0",
			wantKmsgSub: "primary touch device not found, skipping relabel",
		},
		{
			name:        "non-numeric event name ignored",
			cmdline:     contract.NextMinitouchBootArg,
			events:      map[string]string{"event3extra": NextPrimaryTouchName},
			initLabel:   "u:object_r:input_device:s0",
			wantKmsgSub: "primary touch device not found, skipping relabel",
		},
		{
			name:        "trailing space in sysfs name rejected",
			cmdline:     contract.NextMinitouchBootArg,
			events:      map[string]string{"event3": NextPrimaryTouchName + " "},
			initLabel:   "u:object_r:input_device:s0",
			wantKmsgSub: "primary touch device not found, skipping relabel",
		},
		{
			name:        "multiple matches skipped",
			cmdline:     contract.NextMinitouchBootArg,
			events:      map[string]string{"event3": NextPrimaryTouchName, "event4": NextPrimaryTouchName},
			initLabel:   "u:object_r:input_device:s0",
			wantKmsgSub: "multiple primary touch devices, skipping relabel",
		},
		{
			name:        "duplicate sysfs match fails closed even if first node is symlink",
			cmdline:     contract.NextMinitouchBootArg,
			events:      map[string]string{"event3": NextPrimaryTouchName, "event4": NextPrimaryTouchName},
			symlinkEv:   "event3",
			initLabel:   "u:object_r:input_device:s0",
			wantKmsgSub: "multiple primary touch devices, skipping relabel",
		},
		{
			name:        "symlink node skipped",
			cmdline:     contract.NextMinitouchBootArg,
			events:      map[string]string{"event3": NextPrimaryTouchName},
			symlinkEv:   "event3",
			initLabel:   "u:object_r:input_device:s0",
			wantKmsgSub: "primary touch ./dev/input/event3 invalid device node, skipping",
		},
		{
			name:        "missing device node skipped",
			cmdline:     contract.NextMinitouchBootArg,
			events:      map[string]string{"event3": NextPrimaryTouchName},
			missingNode: "event3",
			initLabel:   "u:object_r:input_device:s0",
			wantKmsgSub: "primary touch ./dev/input/event3 invalid device node, skipping",
		},
		{
			name:        "unexpected label skipped",
			cmdline:     contract.NextMinitouchBootArg,
			events:      map[string]string{"event3": NextPrimaryTouchName},
			initLabel:   "u:object_r:device:s0",
			wantKmsgSub: "unexpected label u:object_r:device:s0, skipping",
		},
		{
			name:        "ls label read failure skipped",
			cmdline:     contract.NextMinitouchBootArg,
			events:      map[string]string{"event3": NextPrimaryTouchName},
			initLabel:   "u:object_r:input_device:s0",
			lsFail:      true,
			wantKmsgSub: "unexpected label , skipping",
		},
		{
			name:        "chcon failure logs warning and exits 0",
			cmdline:     contract.NextMinitouchBootArg,
			events:      map[string]string{"event3": NextPrimaryTouchName},
			initLabel:   "u:object_r:input_device:s0",
			chconFail:   true,
			wantChcon:   "u:object_r:" + NextTouchDeviceType + ":s0 ./dev/input/event3",
			wantKmsgSub: "relabel failed",
		},
		{
			name:        "stale label after chcon logs failure",
			cmdline:     contract.NextMinitouchBootArg,
			events:      map[string]string{"event3": NextPrimaryTouchName},
			initLabel:   "u:object_r:input_device:s0",
			staleAfter:  true,
			wantChcon:   "u:object_r:" + NextTouchDeviceType + ":s0 ./dev/input/event3",
			wantKmsgSub: "relabel failed",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			mustWrite := func(rel, data string) {
				t.Helper()
				p := filepath.Join(dir, rel)
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			mustWrite("proc/cmdline", c.cmdline+"\n")
			if c.devInputLink {
				realDir := filepath.Join(dir, "real_input")
				if err := os.MkdirAll(realDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Join(dir, "dev"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(realDir, filepath.Join(dir, "dev", "input")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			} else if err := os.MkdirAll(filepath.Join(dir, "dev", "input"), 0o700); err != nil {
				t.Fatal(err)
			}
			for ev, devName := range c.events {
				mustWrite(filepath.Join("sys", "class", "input", ev, "device", "name"), devName+"\n")
				if ev == c.missingNode || c.devInputLink {
					continue
				}
				evPath := filepath.Join(dir, "dev", "input", ev)
				if ev == c.symlinkEv {
					target := filepath.Join(dir, "target")
					mustWrite("target", "")
					if err := os.Symlink(target, evPath); err != nil {
						t.Skipf("symlink unavailable: %v", err)
					}
				} else {
					mustWrite(filepath.Join("dev", "input", ev), "")
				}
			}
			mustWrite("label_state", c.initLabel+"\n")

			fake := `
chmod() { echo "UNEXPECTED chmod $*" >&2; exit 91; }
chown() { echo "UNEXPECTED chown $*" >&2; exit 92; }
labelof() {
  [ "$1" = -Zd ] || return 1
`
			if c.lsFail {
				fake += "  return 1\n}\n"
			} else {
				fake += "  read -r cur < ./label_state\n  echo \"$cur $2\"\n}\n"
			}
			fake += `chcon() {
  echo "$1 $2" >> ./chcon_calls
`
			if c.chconFail {
				fake += "  return 1\n"
			} else if c.staleAfter {
				fake += "  return 0\n"
			} else {
				fake += "  echo \"$1\" > ./label_state\n  return 0\n"
			}
			fake += "}\n"

			cmd := exec.Command(sh, "-c", fake+script)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("script failed: %v: %s", err, out)
			}

			chconRaw, _ := os.ReadFile(filepath.Join(dir, "chcon_calls"))
			gotChcon := strings.TrimSpace(string(chconRaw))
			if gotChcon != c.wantChcon {
				t.Fatalf("chcon calls = %q, want %q", gotChcon, c.wantChcon)
			}
			kmsgRaw, _ := os.ReadFile(filepath.Join(dir, "kmsg"))
			gotKmsg := string(kmsgRaw)
			if c.wantNoKmsg {
				if gotKmsg != "" {
					t.Fatalf("unexpected kmsg: %q", gotKmsg)
				}
			} else if !strings.Contains(gotKmsg, c.wantKmsgSub) {
				t.Fatalf("kmsg = %q, want substring %q", gotKmsg, c.wantKmsgSub)
			}
		})
	}
}
