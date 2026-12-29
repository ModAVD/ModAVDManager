package report

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"modavd/internal/root"
	"modavd/internal/testutil"
)

// linuxTestHost answers the hardware questions from a fake file system and the rest from the scenario.
type linuxTestHost struct {
	*fakeHost
	facts linuxFacts
}

func (h linuxTestHost) OS(ctx context.Context) (OSInfo, error) { return h.facts.OS(ctx) }
func (h linuxTestHost) Processors(ctx context.Context) ([]Processor, error) {
	return h.facts.Processors(ctx)
}
func (h linuxTestHost) VideoControllers(ctx context.Context) ([]VideoController, error) {
	return h.facts.VideoControllers(ctx)
}

func linuxFiles(files map[string]string) linuxFacts {
	out := fstest.MapFS{}
	for name, text := range files {
		out[name] = &fstest.MapFile{Data: []byte(text)}
	}
	return linuxFacts{out}
}

func fullLinux() map[string]string {
	return map[string]string{
		"etc/os-release":            "NAME=\"Ubuntu\"\nPRETTY_NAME=\"Ubuntu 26.04 LTS\"\nHOME_URL=\"https://www.ubuntu.com/\"\n",
		"etc/hostname":              "private-host\n",
		"proc/sys/kernel/osrelease": "7.0.0-14-generic\n",
		"proc/meminfo":              "MemTotal:       33554432 kB\nMemFree:         1000 kB\nMemAvailable:   16777216 kB\n",
		"proc/cpuinfo": "processor\t: 0\nmodel name\t: Fake CPU 9\nphysical id\t: 0\ncore id\t: 0\n\n" +
			"processor\t: 1\nmodel name\t: Fake CPU 9\nphysical id\t: 0\ncore id\t: 0\n\n" +
			"processor\t: 2\nmodel name\t: Fake CPU 9\nphysical id\t: 0\ncore id\t: 1\n\n",
		"sys/class/drm/version":                   "drm 1.1.0\n",
		"sys/class/drm/card0/device/uevent":       "DRIVER=amdgpu\nPCI_CLASS=30000\nPCI_ID=1002:744C\nPCI_SLOT_NAME=0000:03:00.0\n",
		"sys/class/drm/card0-DP-1/device/uevent":  "DRIVER=connector\n",
		"sys/class/drm/card1/device/uevent":       "MODALIAS=platform\n",
		"sys/class/drm/renderD128/device/uevent":  "DRIVER=render-node\n",
		"sys/class/dmi/id/product_serial":         "SERIAL-OF-THIS-COMPUTER\n",
		"etc/machine-id":                          "0123456789abcdef0123456789abcdef\n",
		"sys/class/net/eth0/address":              "02:42:ac:11:00:02\n",
		"sys/class/drm/card0/device/subsystem_id": "0x0001\n",
	}
}

// linuxTestRoot is a root with instance 1 on ports that no real root uses.
func linuxTestRoot(t *testing.T) *root.Root {
	t.Helper()
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	writeConfigFile(t, r.Dir, root.MetadataFile, `{"portBase":45000,"adbServerPort":45050,"scriptAdbServerPort":45049,
		"instances":{"1":{"engine":"next","memoryMb":4096}}}`)
	writeConfigFile(t, r.Dir, "avd/mas_1.avd/config.ini", "avd.id=mas_1\navd.name=mas_1\navd.ini.displayname=PrivateTitle\n"+
		"hw.ramSize=4096\nmodavd.graphicsBackend=opengl\nmodavd.gl_renderer=PrivateRenderer\nmodavd.soc_model=PrivateSoC\n")
	writeConfigFile(t, r.Dir, "avd/mas_1.avd/modavd.toml", "# PrivateNote\n[emulator]\nnext_render_mode = \"software\"\n"+
		"[guest]\nnext_gl_renderer = \"PrivateRenderer\"\nnext_soc_model = \"PrivateSoC\"\n")
	return r
}

func zipText(t *testing.T, path string) string {
	t.Helper()
	var all strings.Builder
	for name, data := range readZipEntries(t, path) {
		all.WriteString(name + "\n" + string(data) + "\n")
	}
	return all.String()
}

func TestLinuxReportLeavesOutPrivateData(t *testing.T) {
	const home = "/home/alicewang"
	for name, value := range map[string]string{
		"HOME": home, "USERPROFILE": home, "USER": "alicewang", "LOGNAME": "alicewang",
		"DISPLAY": "private-display:0", "WAYLAND_DISPLAY": "", "XDG_SESSION_TYPE": "x11", "XDG_CURRENT_DESKTOP": "ubuntu:GNOME",
	} {
		t.Setenv(name, value)
	}
	r := linuxTestRoot(t)
	const secrets = "keep-this-line\n" +
		"started by alicewang on private-host as zq\n" +
		"avd in " + home + "/ModAVD/avd and '/home/someone else/x'\n" +
		"open /media/elsewhere/file: no such file\n" +
		"bearer token=TOKENVALUE123\n" +
		"mail alice.w@example.com\n" +
		"proxy 192.168.1.23:7890 and fe80::1ff:fe23:4567:890a\n" +
		"mac 02:42:ac:11:00:02\n" +
		"serial: SERIALVALUE\n" +
		"id 0123456789abcdef0123456789abcdef\n" +
		"-append modavd.gl_renderer=UHJpdmF0ZQ== modavd.soc_model=U29D quiet\n"
	writeConfigFile(t, r.Dir, "logs/mas_1-20261229-120000.log", secrets+r.Dir+"\n")
	writeConfigFile(t, r.Dir, "logs/mas_1-window.log", "window "+secrets)
	writeConfigFile(t, r.Dir, "logs/other.log", "not-an-instance-log\n")
	writeConfigFile(t, r.Dir, "avd/mas_1.avd/launch.log", secrets)

	var sc scenario
	if err := json.Unmarshal([]byte(`{"Drive":{"AvailableFreeSpace":107374182400,"TotalSize":214748364800,"DriveFormat":"ext4"},
		"Run":{"emulator-check":{"Stdout":"accel:\n0\nKVM (version 12) is installed and usable.\naccel\n"}}}`), &sc); err != nil {
		t.Fatal(err)
	}
	host := linuxTestHost{&fakeHost{sc: &sc}, linuxFiles(fullLinux())}
	report := linuxReport(host.facts, nil, nativeIdentity{homes: []string{home}, hosts: []string{"private-host"}, users: []string{"alicewang", "zq"}}, testOpen)
	config, err := json.Marshal(report.config(t.Context(), r, host, report.instances(r), CollectOptions{}))
	if err != nil {
		t.Fatal(err)
	}
	out := testutil.TempDir(t)
	result, err := report.collect(t.Context(), r, host, CollectOptions{OutDir: out, StageDir: testutil.TempDir(t), NoExplorer: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Folder != out {
		t.Errorf("the folder is %q, want %q", result.Folder, out)
	}
	all := zipText(t, result.ZipPath)
	for _, private := range []string{
		"alicewang", "private-", "/home", "/media", "elsewhere", " zq", "TOKENVALUE", "SERIAL", "alice.w", "example.com", "192.168", "7890", "fe80",
		"02:42", "0123456789abcdef", "UHJpdmF0ZQ", "U29D", "Private", "0000:03", "not-an-instance-log", r.Dir, filepath.ToSlash(r.Dir),
	} {
		if strings.Contains(all, private) {
			t.Errorf("the report contains %q", private)
		}
		if strings.Contains(string(config), private) {
			t.Errorf("the configuration contains %q", private)
		}
	}
	for _, want := range []string{
		"ModAVD Linux 问题信息", "系统：Ubuntu 26.04 LTS（内核 7.0.0-14-generic，", "CPU：Fake CPU 9（2 物理核，3 逻辑核）", "内存：32 GiB（可回收及空闲 16.0 GiB）",
		"显卡：AMD 1002:744c（驱动 amdgpu）", "显卡：未知显卡（驱动未知）", "桌面会话：x11，ubuntu:GNOME，X11 显示有，Wayland 显示没有",
		"硬件加速：KVM：当前用户可以使用；模拟器检查退出码 0：accel: 0 KVM (version 12) is installed and usable. accel",
		"实例 1（4096 MiB）", "剩余 100.00 GB", "hw.ramSize=4096\nmodavd.graphicsBackend=opengl\n", "emulator.next_graphics_backend = auto（config.ini 里有旧版保存的选择就沿用，没有就是 Vulkan）", `emulator.next_render_mode = 固定为 "software"`, "guest.next_soc_model = 固定为 已隐藏的名称", "已收集本目录模拟器日志：3 份", "window keep-this-line",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the report lacks %q", want)
		}
	}
	if strings.Contains(all, "connector") || strings.Contains(all, "render-node") {
		t.Error("a connector or render node was taken for a graphics card")
	}
}

// Only the two backends are copied: the file is free text.
func TestReportedGraphicsBackend(t *testing.T) {
	for value, want := range map[string]bool{"vulkan": true, "opengl": true, "": false, "opengl PrivateGPU": false, "PrivateGPU": false} {
		if got := nativeConfigValue("modavd.graphicsBackend", value); got != want {
			t.Errorf("%q: %t", value, got)
		}
	}
	for _, key := range []string{"modavd.soc_manufacturer", "modavd.soc_model", "modavd.gl_vendor", "modavd.gl_renderer"} {
		if nativeConfigValue(key, "vulkan") {
			t.Errorf("%s is copied", key)
		}
	}
}

// What a small server lacks is written down and stops nothing.
func TestLinuxReportWithoutKVMAndGraphics(t *testing.T) {
	for _, name := range []string{"DISPLAY", "WAYLAND_DISPLAY", "XDG_SESSION_TYPE", "XDG_CURRENT_DESKTOP"} {
		t.Setenv(name, "")
	}
	for _, tc := range []struct {
		name string
		kvm  error
		want string
	}{
		{"no device", &fs.PathError{Op: "access", Path: "/dev/kvm", Err: fs.ErrNotExist}, "KVM：没有 KVM 设备"},
		{"no permission", fs.ErrPermission, "KVM：有 KVM 设备，但当前用户不能读写"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := linuxTestHost{&fakeHost{sc: &scenario{DriveErr: "no drive"}}, linuxFiles(nil)}
			out := testutil.TempDir(t)
			result, err := linuxReport(host.facts, tc.kvm, nativeIdentity{}, testOpen).collect(t.Context(), linuxTestRoot(t), host,
				CollectOptions{OutDir: out, StageDir: testutil.TempDir(t), NoExplorer: true})
			if err != nil {
				t.Fatal(err)
			}
			summary := string(readZipEntries(t, result.ZipPath)["summary.txt"])
			for _, want := range []string{tc.want + "；模拟器检查未完成", "显卡：没有找到显卡", "系统：读不到", "桌面会话：类型未知，X11 显示没有，Wayland 显示没有", "组件 platform-tools：未安装"} {
				if !strings.Contains(summary, want) {
					t.Errorf("summary lacks %q:\n%s", want, summary)
				}
			}
		})
	}
}

// What the check of the Android Emulator prints to a user outside the kvm group (cpu_accelerator.cc).
const noKVMAccess = "This user doesn't have permissions to use KVM (/dev/kvm).\n" +
	"The KVM line in /etc/group is: [kvm:x:36:bobsmith,carol]\n\n" +
	"If the current user has KVM permissions,\nthe KVM line in /etc/group should end with \":\" followed by your username.\n\n" +
	"You may need to log out and back in for changes to take effect.\n"

func TestLinuxReportKeepsTheKVMVerdict(t *testing.T) {
	files := fullLinux()
	files["proc/sys/kernel/osrelease"] = "5.15.153.1-microsoft-standard-WSL2\n"
	for _, tc := range []struct{ name, stdout, stderr, want string }{
		{"no permission", "accel:\n11\n" + noKVMAccess + "\naccel\n", "ProbeKVM: " + noKVMAccess,
			"模拟器检查退出码 11：accel: 11 This user doesn't have permissions to use KVM ([路径])."},
		{"other words", "accel:\n11\nkvm:x:36:bobsmith,carol\nask bobsmith@example.com\nyour username is missing\n", "",
			"模拟器检查退出码 11：accel: 11 [用户组] ask [邮箱] [含账号或凭据字段的整行已移除]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output, err := json.Marshal(map[string]any{"Run": map[string]any{"emulator-check": map[string]any{"Exit": 11, "Stdout": tc.stdout, "Stderr": tc.stderr}}})
			if err != nil {
				t.Fatal(err)
			}
			var sc scenario
			if err := json.Unmarshal(output, &sc); err != nil {
				t.Fatal(err)
			}
			host := linuxTestHost{&fakeHost{sc: &sc}, linuxFiles(files)}
			report, r := linuxReport(host.facts, fs.ErrPermission, nativeIdentity{}, testOpen), linuxTestRoot(t)
			want := "KVM：有 KVM 设备，但当前用户不能读写；" + tc.want
			config := report.config(t.Context(), r, host, report.instances(r), CollectOptions{})
			if config.Acceleration != want {
				t.Errorf("got  %q\nwant %q", config.Acceleration, want)
			}
			result, err := report.collect(t.Context(), r, host, CollectOptions{OutDir: testutil.TempDir(t), StageDir: testutil.TempDir(t), NoExplorer: true})
			if err != nil {
				t.Fatal(err)
			}
			for name, text := range map[string]string{"the summary": result.Summary, "the copied text": config.Text} {
				for _, line := range []string{"\n硬件加速：" + want + "\n", "系统：Ubuntu 26.04 LTS（内核 5.15.153.1-microsoft-standard-WSL2，x86_64）\n"} {
					if !strings.Contains(text, line) {
						t.Errorf("%s lacks %q:\n%s", name, line, text)
					}
				}
				if strings.Contains(text, "bobsmith") || strings.Contains(text, "carol") {
					t.Errorf("%s names other accounts:\n%s", name, text)
				}
			}
		})
	}
}

func TestOtherFolder(t *testing.T) {
	home := testutil.TempDir(t)
	desktop, asked := filepath.Join(home, "Desktop"), filepath.Join(home, "asked")
	for _, tc := range []struct{ asked, out, want string }{
		{"", desktop, ""}, {"", home, home}, {asked, asked, asked},
	} {
		if got := otherFolder(tc.asked, tc.out, home); got != tc.want {
			t.Errorf("asked %q, saved in %q: got %q, want %q", tc.asked, tc.out, got, tc.want)
		}
	}
}

func TestLinuxReportFollowsNoLinks(t *testing.T) {
	r := linuxTestRoot(t)
	outside := testutil.TempDir(t)
	writeConfigFile(t, outside, "private.log", "outside-marker\n")
	writeConfigFile(t, outside, "mas_2.avd/config.ini", "avd.id=mas_2\n")
	writeConfigFile(t, outside, "mas_2.avd/launch.log", "outside-marker\n")
	writeConfigFile(t, r.Dir, "logs/mas_1-real.log", "inside-marker\n")
	for target, link := range map[string]string{
		filepath.Join(outside, "private.log"): filepath.Join(r.Dir, "avd", "mas_1.avd", "launch.log"),
		filepath.Join(outside, "mas_2.avd"):   filepath.Join(r.Dir, "avd", "mas_2.avd"),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("no links here: %v", err)
		}
	}
	host := linuxTestHost{&fakeHost{sc: &scenario{}}, linuxFiles(nil)}
	result, err := linuxReport(host.facts, nil, nativeIdentity{}, testOpen).collect(t.Context(), r, host,
		CollectOptions{OutDir: testutil.TempDir(t), StageDir: testutil.TempDir(t), NoExplorer: true})
	if err != nil {
		t.Fatal(err)
	}
	all := zipText(t, result.ZipPath)
	if strings.Contains(all, "outside-marker") || strings.Contains(all, "mas_2") || !strings.Contains(all, "inside-marker") {
		t.Errorf("links were followed, or the real log is missing:\n%s", all)
	}
	if !strings.Contains(all, "一个模拟器日志因类型、链接或权限被跳过") {
		t.Error("the skipped link is not mentioned")
	}
}
