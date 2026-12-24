package hostlaunch

import (
	"context"
	"fmt"
	"modavd/internal/emu/contract"
	"os"
	"path/filepath"
	"slices"

	emuboot "modavd/internal/emu/boot"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/keymap"
	"modavd/internal/root"
)

type SpawnPlan struct {
	Engine    engine.Kind
	Args, Env []string
	LogPath   string
	PresentPipe *PresentPipePair
}

type SpawnEffects struct {
	Executable  func(*root.Root, engine.Kind) string
	Environment func(*root.Root, bool, engine.Kind, int, string, ...string) ([]string, error)
	Stopped     func() bool
	Start       func(string, []string, host.StartOptions) (host.Process, error)
}

// Spawn keeps the configuration lock through the existing Windows window
// keymap check and actual spawn. It never launches after an observed stop.
func Spawn(ctx context.Context, runtime *root.Root, i int, plan SpawnPlan, fx SpawnEffects) (host.Process, error) {
	selected := false
	cache := runtime.ShaderCacheDir()
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return host.Process{}, errs.Wrap(errs.Internal, err, fmt.Sprintf("建着色器缓存目录 %s 失败: %v", cache, err))
	}
	if err := os.MkdirAll(filepath.Dir(plan.LogPath), 0o755); err != nil {
		return host.Process{}, errs.Wrap(errs.Internal, err, fmt.Sprintf("建日志目录 %s 失败: %v",
			filepath.Dir(plan.LogPath), err))
	}
	env := plan.Env
	if root.CurrentPlatform().Windows() && !slices.Contains(plan.Args, "-no-window") {
		// Keymap writes take this same lock and probe the running process.
		// Release it only after the launcher exists or its spawn has failed.
		lock, err := runtime.LockInstanceConfig(i)
		if err != nil {
			return host.Process{}, err
		}
		defer lock.Unlock()
		if err := contract.CtxErr(ctx); err != nil {
			return host.Process{}, err
		}
		target, err := runtime.LaunchRuntime()
		if err != nil {
			return host.Process{}, err
		}
		runtime, selected = target, true
		attach, err := keymap.CheckLaunch(runtime, i, runtime.EmulatorExe())
		if err != nil {
			return host.Process{}, err
		}
		env = append(env, KeymapEnv(runtime, i, attach)...)
	}
	exe := fx.Executable(runtime, plan.Engine)
	env, err := fx.Environment(runtime, selected, plan.Engine, i, cache, env...)
	if err != nil {
		return host.Process{}, err
	}
	options := host.StartOptions{
		Dir:        filepath.Dir(exe),
		Env:        StripPresentPipeEnv(env),
		OutputPath: plan.LogPath,
	}
	if plan.PresentPipe != nil {
		plan.PresentPipe.Engine(&options)
	}
	// Lock acquisition and reading the selected keymap can both take time.
	if fx.Stopped != nil && fx.Stopped() {
		return host.Process{}, emuboot.ErrStopped
	}
	if err := contract.CtxErr(ctx); err != nil {
		return host.Process{}, err
	}
	p, err := fx.Start(exe, plan.Args, options)
	if err != nil {
		if p.PID != 0 && p.Created != 0 {
			return p, err
		}
		return host.Process{}, errs.WithBootResult(errs.Wrap(errs.LaunchFailed, err,
			fmt.Sprintf("ModAVD 实例 %d 启动失败（%s 没能运行）: %v", i, filepath.Base(exe), err)),
			errs.BootResultLaunchSpawnFailed)
	}
	return p, nil
}
