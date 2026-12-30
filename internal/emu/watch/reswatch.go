package watch

import (
	"context"
	"fmt"
	"modavd/internal/emu/contract"
	"strings"
	"time"

	"modavd/internal/guest"
	"modavd/internal/instsettings"
	"modavd/internal/root"
)

// ResWatchTimeout bounds the guest resource-watch daemon start/stop command.
const ResWatchTimeout = 20 * time.Second

// SetupResWatch starts or stops the guest resource file watcher according to settings.
func (s *Service) SetupResWatch(ctx context.Context, i int, settings instsettings.Settings) {
	if !root.CurrentPlatform().Windows() {
		return
	}
	remote, ok := s.PushGuestScript(ctx, i, guest.ResWatch)
	if !ok {
		return
	}
	if !settings.ResourceWatch {
		s.Shell(ctx, i, "su 0 sh "+remote+" off", ResWatchTimeout)
		s.ReportResWatch(i, settings, "", "")
		return
	}
	started, status := cutStatus(s.Shell(ctx, i, withStatus("su 0 sh "+remote+" daemon", remote), ResWatchTimeout).Out)
	s.ReportResWatch(i, settings, started, status)
}

// ReportResWatch logs what the script said to "daemon" and "status", whichever way it was started.
func (s *Service) ReportResWatch(i int, settings instsettings.Settings, started, status string) {
	if !settings.ResourceWatch {
		s.log().Infof("实例 %d 资源文件监视: 已按 %s 关闭", i, settings.Origin(instsettings.KeyResourceWatch))
		return
	}
	if warn, msg := ResWatchReport(i, started, status); warn {
		s.log().Warnf("%s", msg)
	} else {
		s.log().Infof("%s", msg)
	}
}

// ResWatchReport judges `modavd-reswatch.sh daemon` + `status`.
func ResWatchReport(i int, started, status string) (warn bool, msg string) {
	lines := parseStatusLines(status)
	if lines["watchers"] == "" || lines["errwatch"] == "" {
		return true, fmt.Sprintf("实例 %d 资源文件监视没起来: %s", i, contract.Tail(strings.TrimSpace(started)+" / "+status, 300))
	}
	var games []string
	for _, line := range contract.OutputLines(status) {
		pkg, state, ok := strings.Cut(line, ":")
		state = strings.TrimSpace(state)
		if !ok || pkg == "watchers" || pkg == "errwatch" || state == "" || state == "not installed" {
			continue
		}
		games = append(games, pkg+"（"+ResWatchState(state)+"）")
	}
	if len(games) == 0 {
		return false, fmt.Sprintf("实例 %d 资源文件监视: 守护已起（pid %s，读日志 pid %s），名单里的游戏都没装", i,
			lines["watchers"], lines["errwatch"])
	}
	return false, fmt.Sprintf("实例 %d 资源文件监视: 守护已起（pid %s，读日志 pid %s）；%s", i, lines["watchers"],
		lines["errwatch"], strings.Join(games, "，"))
}

// ResWatchState translates a package status string from modavd-reswatch.sh into Chinese.
func ResWatchState(state string) string {
	if state == "not scanned yet" {
		return "还没扫过"
	}
	watched, scene, _ := strings.Cut(state, "; last scene at ")
	var files, missing int
	if n, err := fmt.Sscanf(watched, "watching %d files, %d missing", &files, &missing); err != nil || n != 2 {
		return state
	}
	text := fmt.Sprintf("盯着 %d 个文件，%d 个不在", files, missing)
	if scene = strings.TrimSpace(scene); scene != "" {
		text += fmt.Sprintf("，上次出错现场 %s", scene)
	}
	return text
}
