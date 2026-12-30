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
//
// When the first check of the network fails (its stock address is Google's), Android stops joining it for good, and no
// boot or reconnect undoes that (ModAVD/ModAVD#897). Saving the network again does, and a scan makes Android join it
// now. A network whose auto-connect the user turned off is left alone. modavd-netprobe.sh has the same test.
const nextWiFiCommand = `su 0 sh -c 'set -- /sys/class/net/wlan0/lower_*; [ -e "$1" ] || { echo none; exit; }; ` +
	`if cmd wifi list-networks | grep -qw VirtWifi; then ` +
	`dumpsys wifi | awk "/ID: [0-9]+ SSID: /{v=/SSID: \"VirtWifi\"/} ` +
	`v&&/DisableReason NETWORK_SELECTION_DISABLED_NO_INTERNET_PERMANENT/{s=1} v&&/allowAutojoin=false/{o=1} END{exit !(s&&!o)}" ` +
	`|| { echo saved; exit; }; ` +
	`cmd wifi add-network VirtWifi open >/dev/null && { cmd wifi start-scan >/dev/null; echo restored; }; exit; fi; ` +
	`cmd wifi add-network VirtWifi open >/dev/null && echo added'`

// saveNextWiFiCommand saves the same network while there is no wlan0 yet. The list decides, not add-network's own words.
const saveNextWiFiCommand = `su 0 sh -c 'cmd wifi list-networks | grep -qw VirtWifi || ` +
	`cmd wifi add-network VirtWifi open >/dev/null; cmd wifi list-networks | grep -qw VirtWifi && echo saved'`

// SaveNextWiFi is for a create that shuts down before the module has made wlan0: with the network saved, Android joins
// it while the first start boots, not some time after it. SetupNextWiFi saves it then if this did not.
func (m Service) SaveNextWiFi(ctx context.Context, i int) {
	res := m.Shell(ctx, i, saveNextWiFiCommand, 0)
	if strings.TrimSpace(res.Out) == "saved" {
		m.Log.Infof("实例 %d 网络: 已存好 Wi-Fi，第一次开机时安卓会自动连接", i)
	} else {
		m.Log.Infof("实例 %d 网络: 还没存上 Wi-Fi，第一次开机时再存: %s", i, contract.Tail(res.Out, 200))
	}
}

// SetupNextWiFi lets the new engine's guest join its Wi-Fi (ModAVD/ModAVD#834). Without it the guest stays on mobile
// data, so nothing here fails a boot.
func (m Service) SetupNextWiFi(ctx context.Context, i int) {
	res := m.Shell(ctx, i, nextWiFiCommand, 0)
	switch out := strings.TrimSpace(res.Out); out {
	case "saved":
	case "added":
		m.Log.Infof("实例 %d 网络: 已存好 Wi-Fi，安卓会自动连接", i)
	case "restored":
		m.Log.Infof("实例 %d 网络: 安卓之前因为联网检测不通停用了 Wi-Fi，已恢复自动连接", i)
	case "none":
		m.Log.Infof("实例 %d 网络: 这次开机没有 Wi-Fi，走移动数据；模块刚更新的实例下次冷启动就有", i)
	default:
		m.Log.Warnf("实例 %d 网络: 没存上 Wi-Fi，走移动数据: %s", i, contract.Tail(res.Out, 200))
	}
}
