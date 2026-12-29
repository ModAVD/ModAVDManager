//go:build darwin && arm64 && cgo

package report

import (
	"context"
	"fmt"

	"modavd/internal/posix"
	"modavd/internal/root"
)

// macReport is the macOS part of the shared report.
func macReport() nativeReport {
	return nativeReport{
		title: "ModAVD macOS 问题信息",
		privacyNote: "隐私提示：问题包只保存在本机，管理器和命令行都不会上传它。\n" +
			"包含硬件、macOS / HVF / Metal、组件版本、实例配置白名单和经过脱敏的本目录模拟器日志。" +
			"不会收集磁盘镜像、截图、账号配置、进程环境、系统崩溃转储或其他应用日志。\n" +
			"常见凭据字段、路径和设备标识会被过滤；上传前仍请检查全部内容。",
		progress: "正在收集：macOS / CPU / 内存 / HVF / Metal",
		identity: localIdentity(),
		open:     posix.OpenDiagnostic,
		system: func(info OSInfo) string {
			return fmt.Sprintf("%s %s（%s，%s）", info.Caption, info.Version, info.BuildNumber, info.OSArchitecture)
		},
		gpu:     func(gpu VideoController) string { return gpu.Name + "（宿主 Metal）" },
		noGPU:   "未报告支持 Metal 的显卡",
		details: []string{"图形说明：宿主 Metal 支持不代表模拟器 Vulkan 或游戏兼容性已通过验证"},
		acceleration: func(ctx context.Context, h Host) string {
			if native, ok := h.(interface {
				HVFSupport(context.Context) (bool, error)
			}); ok {
				if supported, err := native.HVFSupport(ctx); err == nil {
					return "Hypervisor.framework（HVF）内核支持：" + optBool(&supported)
				}
			}
			return "HVF 支持未知"
		},
	}
}

func (h *macHost) configuration(ctx context.Context, r *root.Root) *ConfigResult {
	n := macReport()
	return n.config(ctx, r, h, n.instances(r), CollectOptions{})
}

func (h *macHost) collect(ctx context.Context, r *root.Root, opt CollectOptions) (*CollectResult, error) {
	return macReport().collect(ctx, r, h, opt)
}
