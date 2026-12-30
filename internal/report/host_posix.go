//go:build (darwin && arm64 && cgo) || (linux && amd64)

package report

import (
	"context"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/posix"
)

// posixHost is the part of Host that macOS and Linux share. Their report does not ask for the sources that only
// Windows has.
type posixHost struct{}

func windowsOnly(what string) error {
	return errs.New(errs.Unsupported, what+"目前只支持 Windows")
}

func (posixHost) ComputerSystem(context.Context) (ComputerSystem, error) {
	return ComputerSystem{}, windowsOnly("Windows HypervisorPresent 查询")
}
func (posixHost) OptionalFeatures(context.Context) ([]OptionalFeature, error) {
	return nil, windowsOnly("Windows 可选功能")
}
func (posixHost) Antivirus(context.Context) ([]Antivirus, error) {
	return nil, windowsOnly("Windows 安全中心")
}
func (posixHost) DiskKind(context.Context, string) (string, string, error) {
	return "", "", windowsOnly("Windows 磁盘总线查询")
}
func (posixHost) AppEvents(context.Context) ([]AppEvent, error) {
	return nil, windowsOnly("Windows 事件日志")
}
func (posixHost) CurrentVersion() (CurrentVersion, error) {
	return CurrentVersion{}, windowsOnly("Windows 注册表")
}
func (posixHost) UninstallEntries() ([]UninstallEntry, error) {
	return nil, windowsOnly("Windows 卸载注册表")
}
func (posixHost) ProductVersion(string) (string, error) {
	return "", windowsOnly("Windows 版本资源")
}

func (posixHost) Processes(match func(string) bool) ([]Process, error) {
	processes, err := host.ListProcesses()
	var out []Process
	for _, p := range processes {
		if !match(p.Name) {
			continue
		}
		// Do not expose other processes' command lines or environments to reports.
		out = append(out, Process{PID: p.PID, Name: p.Name, Started: p.StartedAt()})
	}
	return out, err
}

func (posixHost) Listeners() ([]Listener, error) {
	listeners, err := host.Listeners()
	var out []Listener
	for _, l := range listeners {
		out = append(out, Listener{Port: l.Port, PID: l.PID})
	}
	return out, err
}

func (h posixHost) Run(ctx context.Context, exe string, args []string, timeout time.Duration) (RunResult, error) {
	return h.RunEnv(ctx, exe, args, timeout, nil)
}

func (posixHost) RunEnv(ctx context.Context, exe string, args []string, timeout time.Duration, env []string) (RunResult, error) {
	r, err := posix.RunDiagnosticEnv(ctx, exe, args, timeout, env)
	return RunResult{TimedOut: r.TimedOut, ExitCode: r.ExitCode, Stdout: r.Stdout, Stderr: r.Stderr}, err
}
