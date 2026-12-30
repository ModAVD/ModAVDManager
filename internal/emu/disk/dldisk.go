package disk

import (
	"context"
	"crypto/sha256"
	"fmt"
	"modavd/internal/emu/contract"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/guest"
	"modavd/internal/instsettings"
	"modavd/internal/root"
)

const (
	downloadDiskTimeout = 90 * time.Second
	DownloadDiskProbe   = `for img in ` + guest.RemoteDir + `/modavd-dldisk/*/dl.img; do ` +
		`if [ -f "$img" ]; then echo dldisk; break; fi; done; `
	DownloadDiskReleaseTimeout = 2 * time.Second
)

// DownloadDiskReleaseCommand returns the verified shell snippet that releases any mounted download disks.
func DownloadDiskReleaseCommand() string {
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

// SetupDownloadDisk configures or tears down the per-game download disk daemon after boot.
func (s *Service) SetupDownloadDisk(ctx context.Context, i int, settings instsettings.Settings) error {
	if err := contract.CtxErr(ctx); err != nil {
		return err
	}
	in, err := avd.Get(s.Root, i)
	if err != nil {
		return nil
	}
	if s.SkipStep(in, func(d engine.DiskOps) bool { return d.DownloadDisk }, "下载盘") {
		return nil
	}
	if !root.CurrentPlatform().Windows() {
		return nil
	}
	remote, ok := s.PushGuestScript(ctx, i, guest.DownloadDisk)
	if !ok {
		return contract.CtxErr(ctx)
	}
	if !settings.DownloadDisk {
		res := s.Shell(ctx, i, "su 0 sh "+remote+" off", downloadDiskTimeout)
		s.ReportDownloadDisk(i, settings, res.Code, res.Out, "")
		return contract.CtxErr(ctx)
	}
	started, status := cutStatus(s.Shell(ctx, i, withStatus("su 0 sh "+remote+" daemon", remote), downloadDiskTimeout).Out)
	s.ReportDownloadDisk(i, settings, 0, started, status)
	return contract.CtxErr(ctx)
}

// ReportDownloadDisk logs what the script said, whichever way it was started: code and out of "off", or out of
// "daemon" and of "status".
func (s *Service) ReportDownloadDisk(i int, settings instsettings.Settings, code int, out, status string) {
	if !settings.DownloadDisk {
		notes := DownloadDiskNotes(out)
		if code != 0 {
			// No word from the script: adb's own says why, a timeout for one (the script goes on in the guest).
			if why := strings.TrimSpace(out); notes == "" && why != "" {
				notes = "（" + contract.Tail(why, 200) + "）"
			}
			s.log().Warnf("实例 %d 下载盘: 按 %s 关闭没做完%s", i, settings.Origin(instsettings.KeyDownloadDisk), notes)
		} else {
			s.log().Infof("实例 %d 下载盘: 已按 %s 关闭%s", i, settings.Origin(instsettings.KeyDownloadDisk), notes)
		}
		return
	}
	if warn, msg := DownloadDiskReport(i, out, status); warn {
		s.log().Warnf("%s", msg)
	} else {
		s.log().Infof("%s", msg)
	}
}

// DownloadDiskReport formats the watcher startup + status output into one log line.
func DownloadDiskReport(i int, started, status string) (warn bool, msg string) {
	lines := parseStatusLines(status)
	if lines["watchers"] == "" {
		return true, fmt.Sprintf("实例 %d 下载盘没起来: %s", i, contract.Tail(strings.TrimSpace(started)+" / "+status, 300))
	}
	var games []string
	for _, line := range contract.OutputLines(status) {
		pkg, state, ok := strings.Cut(line, ":")
		state = strings.TrimSpace(state)
		if !ok || pkg == "watchers" || state == "" || state == "not installed" {
			continue
		}
		games = append(games, pkg+"（"+DownloadDiskState(state)+"）")
	}
	if len(games) == 0 {
		return false, fmt.Sprintf("实例 %d 下载盘: 守护已起（pid %s），名单里的游戏都没装", i, lines["watchers"])
	}
	return false, fmt.Sprintf("实例 %d 下载盘: 守护已起（pid %s）；%s", i, lines["watchers"], strings.Join(games, "，"))
}

// DownloadDiskState translates modavd-dldisk.sh status phrases into Chinese log text.
func DownloadDiskState(state string) string {
	switch {
	case state == "on its disk":
		return "下载目录已在下载盘上"
	case state == "nothing done yet":
		return "游戏开着，等它退出后再挂"
	case state == "cannot adopt the plain download":
		return "没能把已有的下载进度带到下载盘上，保留普通目录和下载盘"
	case state == "the old disk is still busy, downloads stay in the plain folder":
		return "旧下载盘还没卸掉，先在普通目录里下载"
	case strings.HasPrefix(state, "less than 2 GB free"):
		return "数据盘剩余不到 2 GB，没挂"
	case strings.HasPrefix(state, "the disk failed 3 times"):
		msg := "下载盘连续 3 次没挂上，本次开机不再重试，游戏用普通目录下载"
		if i := strings.Index(state, "(last: "); i >= 0 {
			msg += "（最后一次：" + strings.TrimSuffix(state[i+len("(last: "):], ")") + "）"
		}
		return msg
	}
	return state
}

// DownloadDiskNotes extracts modavd-dldisk notes as a parenthesized suffix.
func DownloadDiskNotes(out string) string {
	var notes []string
	for _, line := range contract.OutputLines(out) {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "modavd-dldisk: "); ok {
			notes = append(notes, rest)
		}
	}
	if len(notes) == 0 {
		return ""
	}
	return "（" + strings.Join(notes, "；") + "）"
}
