// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"modavd/internal/errs"
	"modavd/internal/gamesource"
)

// An endpoint can be reused for another instance. Never carry an app selection
// or cached size estimate from the previous Android boot to its successor.
func adbSourceID(port int, boot string) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "adb:%d:%s", port, boot)))
}

// ADBSource probes a single, explicit loopback port. It starts no emulator and
// never consults a vendor installation or the default adb server.
func (m *Service) ADBSource(ctx context.Context, port int) (gamesource.Player, error) {
	d, err := m.directDevice(ctx, port, "")
	if err != nil {
		return gamesource.Player{}, err
	}
	defer d.disconnect()
	return gamesource.Player{
		Source: gamesource.Source{Kind: "adb", Index: port, Install: adbSourceID(port, d.bootID)},
		Name:   d.serial, Port: port, Running: true, Ready: true,
	}, nil
}

var connectADBSource = (*Service).connectImportDevice

// Folder reads, estimates and imports can overlap, including while a canceled
// request is still returning. Only the last user may drop a transport we made.
type adbEndpoint struct{ server, port int }
type adbUse struct {
	users int
	owner importDevice
}

// adbPrompt is a transport we made that the source device has not authorized
// yet. Dropping it could take the prompt off the device's screen, so it stays
// for a while, and the connection that follows is still ours to drop.
type adbPrompt struct {
	owner importDevice
	timer *time.Timer
}

var adbPromptWait = 2 * time.Minute

var directUses = struct {
	sync.Mutex
	active  map[adbEndpoint]*adbUse
	prompts map[adbEndpoint]*adbPrompt
}{active: make(map[adbEndpoint]*adbUse), prompts: make(map[adbEndpoint]*adbPrompt)}

func (m *Service) acquireADBSource(ctx context.Context, port int) (importDevice, error) {
	key := adbEndpoint{m.Root.ScriptAdbServerPort(), port}
	directUses.Lock()
	use := directUses.active[key]
	if use == nil {
		use = &adbUse{}
		directUses.active[key] = use
	}
	use.users++
	directUses.Unlock()

	d, err := connectADBSource(m, ctx, port)
	owner := d
	d.release = sync.OnceFunc(func() {
		directUses.Lock()
		defer directUses.Unlock()
		prompt := directUses.prompts[key]
		switch {
		case err != nil && (owner.unauthorized || prompt != nil && !owner.fresh):
			keepADBPrompt(key, owner)
		case owner.fresh || prompt != nil:
			if prompt != nil {
				prompt.timer.Stop()
				delete(directUses.prompts, key)
			}
			owner.fresh = true
			use.owner = owner
		}
		use.users--
		if use.users == 0 {
			delete(directUses.active, key)
			use.owner.disconnect()
		}
	})
	return d, err
}

// keepADBPrompt leaves the unauthorized transport to key for adbPromptWait
// from now on. The caller holds directUses.
func keepADBPrompt(key adbEndpoint, owner importDevice) {
	if old := directUses.prompts[key]; old != nil {
		old.timer.Stop()
		owner = old.owner
	}
	owner.fresh, owner.release = true, nil
	prompt := &adbPrompt{owner: owner}
	prompt.timer = time.AfterFunc(adbPromptWait, func() {
		directUses.Lock()
		defer directUses.Unlock()
		if directUses.prompts[key] != prompt {
			return
		}
		delete(directUses.prompts, key)
		if use := directUses.active[key]; use != nil {
			use.owner = owner // its last user drops the transport
			return
		}
		owner.disconnect()
	})
	directUses.prompts[key] = prompt
}

func (m *Service) directDevice(ctx context.Context, port int, expected string) (importDevice, error) {
	if !directADBSupported {
		return importDevice{}, errs.New(errs.Unsupported, "从模拟器导入游戏需要 Windows")
	}
	if port < 1 || port > 65535 {
		return importDevice{}, errs.New(errs.InvalidArgument, "请输入 1 到 65535 之间的设备端口")
	}
	r, err := m.Root.SnapshotRuntime()
	if err != nil {
		return importDevice{}, err
	}
	m = m.withRuntime(r)
	if importPortConflict(port, r.Ports().InstancePorts(), r.ScriptAdbServerPort(), r.AdbServerPort()) {
		return importDevice{}, errs.Newf(errs.PortConflict, "端口 %d 已保留，请填写源设备的 ADB 调试端口", port)
	}
	probe, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	d, err := m.acquireADBSource(probe, port)
	if err != nil {
		d.disconnect()
		if ctx.Err() != nil {
			return importDevice{}, err
		}
		return importDevice{}, errs.Wrap(errs.NotReady, err, "无法确认本机 ADB 设备，请检查调试端口并在源设备上允许调试")
	}
	if expected != "" && expected != adbSourceID(port, d.bootID) {
		d.disconnect()
		return importDevice{}, errs.New(errs.NotReady, "设备已重启或端口指向了其他设备，请重新连接")
	}
	state, err := d.shell(probe, "getprop sys.boot_completed; pm path --user 0 android")
	if err != nil || !strings.HasPrefix(strings.ReplaceAll(state, "\r", ""), "1\npackage:") {
		d.disconnect()
		return importDevice{}, errs.New(errs.NotReady, "无法读取安卓主用户的应用，请确认源设备已开机并解锁")
	}
	d.direct = true
	return d, nil
}

// Check the tools used by the transfer and the actual APK paths, including splits.
func sourceAPKs(ctx context.Context, d importDevice, pkg string) ([]string, error) {
	apks, err := apkPaths(ctx, d, pkg)
	if !d.direct {
		return apks, err
	}
	if err != nil {
		return nil, errs.Wrap(errs.NotReady, err, "无法识别游戏安装包，请检查源设备的安装方式")
	}
	s := "for tool in tar find stat sha256sum; do command -v $tool >/dev/null || exit 1; done; ps -A -o NAME >/dev/null"
	if _, err := d.shell(ctx, s); err != nil {
		return nil, errs.New(errs.Unsupported, "源设备缺少导入所需的安卓命令，请更换来源")
	}
	var quoted []string
	for _, apk := range apks {
		quoted = append(quoted, importQuote(apk))
	}
	if _, err := d.shell(ctx, "for f in "+strings.Join(quoted, " ")+"; do [ -r \"$f\" ] || exit 1; done"); err != nil {
		return nil, errs.New(errs.NotReady, "无法读取游戏安装包，请检查源设备的读取权限")
	}
	return apks, nil
}

// A missing directory is normal. If the parent cannot be listed, a failed
// test -d alone cannot distinguish that case from a denied lookup.
func checkPublicFolder(ctx context.Context, d importDevice, base string) error {
	parent := path.Dir(base)
	s := "cd /sdcard/Android || exit 1; prev=.; for p in " + importQuote(parent) + " " + importQuote(base) + `; do
		[ ! -L "$p" ] || exit 1
		if [ -d "$p" ]; then
			[ -r "$p" ] && [ -x "$p" ] || exit 1
			prev=$p
		elif [ -e "$p" ]; then
			exit 1
		else
			ls -a "$prev" >/dev/null || exit 1
			break
		fi
	done`
	if _, err := d.shell(ctx, s); err != nil {
		return errs.Newf(errs.NotReady, "无法读取 Android/%s，请检查源设备的存储权限", parent)
	}
	return nil
}
