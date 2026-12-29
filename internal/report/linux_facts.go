package report

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// linuxFacts reads the computer's part of the Linux report. files is the file system from "/"; only the fixed names
// below are read from it, and nothing that identifies the computer or its user (host name, serial numbers, addresses).
type linuxFacts struct{ files fs.FS }

func (l linuxFacts) read(name string) (string, error) {
	f, err := l.files.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, nativeTextLimit))
	return string(data), err
}

// OS is the distribution's name and the kernel's release.
func (l linuxFacts) OS(context.Context) (OSInfo, error) {
	info := OSInfo{Caption: "Linux", Version: "未知", OSArchitecture: "x86_64"}
	// /etc/os-release is normally a link to this copy, which some systems have alone.
	for _, name := range []string{"etc/os-release", "usr/lib/os-release"} {
		text, err := l.read(name)
		if err != nil {
			continue
		}
		if pretty := strings.Trim(keyValues(text, "=")["PRETTY_NAME"], `"'`); pretty != "" {
			info.Caption = pretty
		}
		break
	}
	if release, err := l.read("proc/sys/kernel/osrelease"); err == nil {
		info.Version = strings.TrimSpace(release)
	}
	text, err := l.read("proc/meminfo")
	if err != nil {
		return OSInfo{}, err
	}
	memory := keyValues(text, ":")
	for key, value := range map[string]*float64{"MemTotal": &info.TotalVisibleKB, "MemAvailable": &info.FreePhysicalKB} {
		n, _, _ := strings.Cut(memory[key], " ")
		if *value, err = strconv.ParseFloat(n, 64); err != nil {
			return OSInfo{}, errors.New("读不到内存大小")
		}
	}
	return info, nil
}

func keyValues(text, separator string) map[string]string {
	values := map[string]string{}
	for line := range strings.Lines(text) {
		if key, value, ok := strings.Cut(line, separator); ok {
			values[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return values
}

// Processors has one entry per processor package.
func (l linuxFacts) Processors(context.Context) ([]Processor, error) {
	text, err := l.read("proc/cpuinfo")
	if err != nil {
		return nil, err
	}
	var out []Processor
	index := map[string]int{}
	cores := map[string]bool{}
	for _, block := range strings.Split(text, "\n\n") {
		cpu := keyValues(block, ":")
		thread, ok := cpu["processor"]
		if !ok {
			continue
		}
		pkg := cpu["physical id"]
		i, ok := index[pkg]
		if !ok {
			i = len(out)
			index[pkg] = i
			out = append(out, Processor{Name: cpu["model name"], Cores: new(int64), Threads: new(int64)})
		}
		*out[i].Threads++
		core := cpu["core id"]
		if core == "" { // some virtual machines do not tell
			core = "thread " + thread
		}
		if !cores[pkg+"/"+core] {
			cores[pkg+"/"+core] = true
			*out[i].Cores++
		}
	}
	if len(out) == 0 {
		return nil, errors.New("读不到处理器信息")
	}
	return out, nil
}

var drmCard = regexp.MustCompile(`^card\d+$`) // not a connector such as card0-DP-1

// VideoControllers are the graphics cards the kernel has a display driver for.
func (l linuxFacts) VideoControllers(context.Context) ([]VideoController, error) {
	entries, err := fs.ReadDir(l.files, "sys/class/drm")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []VideoController
	for _, entry := range entries {
		if !drmCard.MatchString(entry.Name()) {
			continue
		}
		text, err := l.read("sys/class/drm/" + entry.Name() + "/device/uevent")
		if err != nil {
			continue // a virtual card without a device
		}
		device := keyValues(text, "=")
		gpu := VideoController{Name: "未知显卡", DriverVersion: device["DRIVER"], PNPDeviceID: strings.ToLower(device["PCI_ID"])}
		vendor, _, _ := strings.Cut(gpu.PNPDeviceID, ":")
		if name := map[string]string{"10de": "NVIDIA", "1002": "AMD", "8086": "Intel"}[vendor]; name != "" {
			gpu.Name = name
		}
		out = append(out, gpu)
	}
	return out, nil
}

// linuxReport is the Linux part of the shared report. kvm is the answer to opening /dev/kvm for reading and writing.
func linuxReport(facts linuxFacts, kvm error, identity nativeIdentity, open func(string, string, bool) (*os.File, error)) nativeReport {
	acceleration := "KVM：当前用户可以使用"
	switch {
	case errors.Is(kvm, fs.ErrNotExist):
		acceleration = "KVM：没有 KVM 设备"
	case kvm != nil:
		acceleration = "KVM：有 KVM 设备，但当前用户不能读写"
	}
	identity.release, _ = facts.read("proc/sys/kernel/osrelease")
	return nativeReport{
		title: "ModAVD Linux 问题信息",
		privacyNote: "隐私提示：问题包只保存在本机，管理器和命令行都不会上传它。\n" +
			"包含硬件、Linux / KVM / 显卡驱动、桌面会话类型、组件版本、实例配置白名单和经过脱敏的本目录模拟器日志。" +
			"不会收集磁盘镜像、截图、账号配置、进程环境、系统日志、崩溃转储或其他应用日志。\n" +
			"常见凭据字段、路径和设备标识会被过滤；上传前仍请检查全部内容。",
		progress: "正在收集：Linux / CPU / 内存 / KVM / 显卡",
		identity: identity,
		open:     open,
		system: func(info OSInfo) string {
			return fmt.Sprintf("%s（内核 %s，%s）", info.Caption, info.Version, info.OSArchitecture)
		},
		gpu: func(gpu VideoController) string {
			text := gpu.Name
			if gpu.PNPDeviceID != "" {
				text += " " + gpu.PNPDeviceID
			}
			if gpu.DriverVersion == "" {
				return text + "（驱动未知）"
			}
			return text + "（驱动 " + gpu.DriverVersion + "）"
		},
		noGPU:        "没有找到显卡",
		details:      []string{"桌面会话：" + linuxSession()},
		acceleration: func(context.Context, Host) string { return acceleration },
	}
}

// linuxSession says only whether there is a display: its address may name the computer.
func linuxSession() string {
	has := func(value string) string {
		if value == "" {
			return "没有"
		}
		return "有"
	}
	kind, desktop := os.Getenv("XDG_SESSION_TYPE"), os.Getenv("XDG_CURRENT_DESKTOP")
	if kind == "" {
		kind = "类型未知"
	}
	if desktop != "" {
		kind += "，" + desktop
	}
	return fmt.Sprintf("%s，X11 显示%s，Wayland 显示%s", kind, has(os.Getenv("DISPLAY")), has(os.Getenv("WAYLAND_DISPLAY")))
}
