package emu

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/guest"
	"modavd/internal/instsettings"
	"modavd/internal/root"
)

// The download disk (guest.DownloadDisk, ModAVD/ModAVD#35). Some games write their resource packages a few KB at a
// time and fsync after every piece; Arknights does about 8 MiB/s that way, whatever the network. Their download
// folder goes onto a disk of its own where fsync returns at once and the folder as a whole is committed every 3 s.
// After a hard kill it is back at its last commit and the game resumes its downloads; what it has unpacked, accounts
// and settings are on /data as before. The script's header has the layers and the measurements.
//
// On by default: nobody finds a switch for this, and a download ten times slower is what people notice.
// Windows only so far: that is where it was measured (API 34 guest, GKI 6.1; the new engine's API 37 image
// with GKI 6.12 was measured on 12-16 too: 7 KB a piece with an fsync after each, 1500 pieces, 17.3 s in a
// plain folder against 6.3 s on the download disk, the same as without fsync).

// MODAVD_DL_DISK=0, or download_disk = false in the instance's modavd.toml (instsettings), removes the disks at the
// next boot (the downloads in flight go back into the plain folders) and starts no watcher.

// downloadDiskTimeout covers the script's wait for the shared storage (20 s), making an image (about a second) and
// the journal replay of one that was in use at a hard kill.
const downloadDiskTimeout = 90 * time.Second

// Piggyback on HOME. A watcher runs even on guests without a game, so look
// for an image, not the watcher or its directory. No extra adb round trip.
const downloadDiskProbe = `for img in ` + guest.RemoteDir + `/modavd-dldisk/*/dl.img; do ` +
	`if [ -f "$img" ]; then echo dldisk; break; fi; done; `

const downloadDiskReleaseTimeout = 2 * time.Second

// Only run the embedded version of the script as root. Read a bounded
// snapshot as shell and pass those same bytes to su, never reopen a path
// under /data/local/tmp after checking it. The sentinel keeps trailing LFs.
func downloadDiskReleaseCommand() string {
	script, err := guest.Script(guest.DownloadDisk)
	if err != nil {
		return ""
	}
	return fmt.Sprintf(`p=%s; [ -f "$p" ] && [ ! -L "$p" ] || exit 0; `+
		`s=$(head -c %d "$p" && echo x) || exit 1; s=${s%%x}; `+
		`set -- $(printf %%s "$s" | sha256sum); [ "$1" = %x ] || exit 0; `+
		`printf %%s "$s" | su 0 sh -s release`,
		guest.Remote(guest.DownloadDisk), len(script)+1, sha256.Sum256(script))
}

// setupDownloadDisk starts the watcher, which makes one pass before it returns: the disks are in place before the
// boot is reported as done and a script starts the game. It has to come after the guest library fixes: their
// framework restart remounts the shared storage and takes everything mounted on it along. settings: off by
// download_disk.
//
// Only a canceled boot is an error: what the script cannot do is a warning (the game then downloads into its plain
// folder), but a cancel has to end the start instead of letting it report the instance ready.
func (m *Manager) setupDownloadDisk(ctx context.Context, i int, settings instsettings.Settings) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	in, err := avd.Get(m.Root, i)
	if err != nil {
		return nil
	}
	if m.skipDiskStep(in, func(d engine.DiskOps) bool { return d.DownloadDisk }, "下载盘") {
		return nil
	}
	if !root.CurrentPlatform().Windows() {
		return nil
	}
	remote, ok := m.pushGuestScript(ctx, i, guest.DownloadDisk)
	if !ok {
		return ctxErr(ctx)
	}
	if !settings.DownloadDisk {
		res := m.shell(ctx, i, "su 0 sh "+remote+" off", downloadDiskTimeout)
		notes := downloadDiskNotes(res.Out)
		if res.Code != 0 {
			m.Log.Warnf("实例 %d 下载盘: 按 %s 关闭没做完%s", i, settings.Origin(instsettings.KeyDownloadDisk), notes)
		} else {
			m.Log.Infof("实例 %d 下载盘: 已按 %s 关闭%s", i, settings.Origin(instsettings.KeyDownloadDisk), notes)
		}
		return ctxErr(ctx)
	}
	started, status := cutStatus(m.shell(ctx, i, withStatus("su 0 sh "+remote+" daemon", remote), downloadDiskTimeout).Out)
	if warn, msg := downloadDiskReport(i, started, status); warn {
		m.Log.Warnf("%s", msg)
	} else {
		m.Log.Infof("%s", msg)
	}
	return ctxErr(ctx)
}

// downloadDiskReport judges `modavd-dldisk.sh daemon` + `status`: running when a watcher pid is listed. The message
// names the listed games that are installed and what the script last said about each.
func downloadDiskReport(i int, started, status string) (warn bool, msg string) {
	lines := parseStatusLines(status)
	if lines["watchers"] == "" {
		return true, fmt.Sprintf("实例 %d 下载盘没起来: %s", i, tail(strings.TrimSpace(started)+" / "+status, 300))
	}
	var games []string
	for _, line := range outputLines(status) {
		pkg, state, ok := strings.Cut(line, ":")
		state = strings.TrimSpace(state)
		if !ok || pkg == "watchers" || state == "" || state == "not installed" {
			continue
		}
		games = append(games, pkg+"（"+downloadDiskState(state)+"）")
	}
	if len(games) == 0 {
		return false, fmt.Sprintf("实例 %d 下载盘: 守护已起（pid %s），名单里的游戏都没装", i, lines["watchers"])
	}
	return false, fmt.Sprintf("实例 %d 下载盘: 守护已起（pid %s）；%s", i, lines["watchers"], strings.Join(games, "，"))
}

// downloadDiskState puts the script's notes into the log's language; one it does not know stays as it is.
func downloadDiskState(state string) string {
	switch {
	case state == "on its disk":
		return "下载目录已在下载盘上"
	case state == "nothing done yet":
		return "游戏开着，等它退出后再挂"
	case strings.HasPrefix(state, "a download is under way"):
		return "有一轮下载是在普通目录里开始的，等它下完再挂"
	case strings.HasPrefix(state, "less than 2 GB free"):
		return "数据盘剩余不到 2 GB，没挂"
	case strings.HasPrefix(state, "the disk failed 3 times"):
		// keep what failed the last time: it is the only clue in the manager's log
		msg := "下载盘连续 3 次没挂上，本次开机不再重试，游戏用普通目录下载"
		if i := strings.Index(state, "(last: "); i >= 0 {
			msg += "（最后一次：" + strings.TrimSuffix(state[i+len("(last: "):], ")") + "）"
		}
		return msg
	}
	return state
}

// downloadDiskNotes is the script's own output as a suffix for a log line ("" when it said nothing).
func downloadDiskNotes(out string) string {
	var notes []string
	for _, line := range outputLines(out) {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "modavd-dldisk: "); ok {
			notes = append(notes, rest)
		}
	}
	if len(notes) == 0 {
		return ""
	}
	return "（" + strings.Join(notes, "；") + "）"
}
