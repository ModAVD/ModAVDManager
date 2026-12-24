package guesttune

import (
	"context"
	"strings"

	"modavd/internal/emu/contract"
)

// nextWiFiCommand saves the open network virt_wifi offers, once per instance; Android then joins it by itself on every
// boot. It adds the network rather than connecting to it: a network the user picked makes Android ask what to do when
// it has no internet, and nothing may pop up over a game. A lower device under wlan0 means the module made it
// (ksu.NextWiFi); the name of the network is fixed in the kernel module.
const nextWiFiCommand = `su 0 sh -c 'set -- /sys/class/net/wlan0/lower_*; [ -e "$1" ] || { echo none; exit; }; ` +
	`cmd wifi list-networks | grep -qw VirtWifi && { echo saved; exit; }; cmd wifi add-network VirtWifi open >/dev/null && echo added'`

// SetupNextWiFi lets the new engine's guest join its Wi-Fi (ModAVD/ModAVD#834). Without it the guest stays on mobile
// data, so nothing here fails a boot.
func (m Service) SetupNextWiFi(ctx context.Context, i int) {
	res := m.Shell(ctx, i, nextWiFiCommand, 0)
	switch out := strings.TrimSpace(res.Out); out {
	case "saved":
	case "added":
		m.Log.Infof("实例 %d 网络: 已存好 Wi-Fi，安卓会自动连接", i)
	case "none":
		m.Log.Infof("实例 %d 网络: 这次开机没有 Wi-Fi，走移动数据；模块刚更新的实例下次冷启动就有", i)
	default:
		m.Log.Warnf("实例 %d 网络: 没存上 Wi-Fi，走移动数据: %s", i, contract.Tail(res.Out, 200))
	}
}
