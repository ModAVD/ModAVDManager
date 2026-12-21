package report

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"modavd/internal/i18n"
)

//go:embed next_services_guest.sh
var nextServicesProbeTemplate string

//go:embed next_services_state.awk
var nextServicesStateAWK string

var nextServicesProbe = strings.Replace(nextServicesProbeTemplate, "@STATE_JSON_AWK@", shellQuote(nextServicesStateAWK), 1)

const nextServicesLimit = 4096

type nextServicesOutput struct {
	buf      bytes.Buffer
	overflow bool
}

func (o *nextServicesOutput) Write(p []byte) (int, error) {
	if n := nextServicesLimit - o.buf.Len(); len(p) > n {
		o.buf.Write(p[:n])
		o.overflow = true
	} else {
		o.buf.Write(p)
	}
	return len(p), nil
}

var nextReportUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type nextServiceSnapshot struct {
	boot   string
	fields map[string]string
	events []string
}

// Validate again at the boundary even though the guest command itself redacts. No
// free-form guest values, even stderr, are written into the report.
func readNextServiceSnapshot(s string) (nextServiceSnapshot, bool) {
	var result nextServiceSnapshot
	lines := strings.Split(strings.TrimRight(s, "\r\n"), "\n")
	if len(s) > nextServicesLimit || len(lines) < 3 || strings.TrimSuffix(lines[0], "\r") != "next-services-v1" {
		return result, false
	}
	boot, ok := strings.CutPrefix(strings.TrimSuffix(lines[1], "\r"), "boot ")
	if !ok || !nextReportUUID.MatchString(boot) || strings.TrimSuffix(lines[len(lines)-1], "\r") != "end "+boot {
		return result, false
	}
	result.boot = boot
	result.fields = map[string]string{}
	seen := map[string]bool{}
	for _, line := range lines[2 : len(lines)-1] {
		key, val, ok := strings.Cut(strings.TrimSuffix(line, "\r"), " ")
		if !ok {
			continue
		}
		if key == "proxy-event" {
			if len(result.events) < 12 && oneOfNextReport(val, "started", "invalid-config", "reloaded", "rules-failed", "rules-missing", "state-write-failed", "redacted") {
				result.events = append(result.events, val)
			}
			continue
		}
		if seen[key] {
			delete(result.fields, key)
			continue
		}
		seen[key] = true
		switch key {
		case "proxy", "cleanup":
			item := strings.Fields(val)
			if len(item) != 2 {
				continue
			}
			receipt, modified := item[0], "unknown"
			if n, err := strconv.ParseInt(item[1], 10, 64); err == nil && n >= 0 && n <= 253402300799 {
				modified = time.Unix(n, 0).UTC().Format(time.RFC3339)
			}
			match := "unknown"
			if !oneOfNextReport(receipt, "missing", "invalid") {
				id, state, ok := strings.Cut(receipt, ":")
				if !ok || !nextReportUUID.MatchString(id) || !oneOfNextReport(state, "ready", "failed") {
					continue
				}
				match = "no"
				if id == boot {
					match = "yes"
				}
			}
			result.fields[key] = fmt.Sprintf("%s; modified_utc=%s; matches_boot=%s", receipt, modified, match)
		case "writer-proxy", "writer-cleanup":
			code, kind, ok := strings.Cut(val, " ")
			n, err := strconv.ParseUint(code, 10, 8)
			if ok && err == nil && oneOfNextReport(kind, "none", "permission", "unavailable", "other") {
				result.fields[key] = fmt.Sprintf("exit=%d; stderr=%s", n, kind)
			}
		case "proxy-dir", "proxy-state", "proxy-log":
			if oneOfNextReport(val, "present", "missing") {
				result.fields[key] = val
			}
		case "proxy-pid":
			if oneOfNextReport(val, "unavailable", "unverified") {
				result.fields[key] = val
			} else if n, err := strconv.ParseUint(val, 10, 31); err == nil && n > 0 {
				result.fields[key] = strconv.FormatUint(n, 10)
			}
		case "proxy-state-read":
			if oneOfNextReport(val, "valid", "invalid", "oversized") {
				result.fields[key] = val
			}
		case "proxy-state-running":
			if oneOfNextReport(val, "true", "false") {
				result.fields[key] = val
			}
		case "proxy-state-rules":
			if oneOfNextReport(val, "ok", "partial", "off", "failed") {
				result.fields[key] = val
			}
		}
	}
	return result, true
}

func oneOfNextReport(value string, allowed ...string) bool {
	for _, s := range allowed {
		if value == s {
			return true
		}
	}
	return false
}

func (s nextServiceSnapshot) field(key string) string {
	if value := s.fields[key]; value != "" {
		return value
	}
	return "unknown"
}

func (s nextServiceSnapshot) proxySummary() string {
	return fmt.Sprintf("proxy/=%s\nproxy.pid=%s\nstate.json=%s; read=%s; stored_running=%s; stored_rules=%s\nproxyd.log=%s; recent_event_kinds=%s\nproxy.egress=unknown\n",
		s.field("proxy-dir"), s.field("proxy-pid"), s.field("proxy-state"), s.field("proxy-state-read"), s.field("proxy-state-running"),
		s.field("proxy-state-rules"), s.field("proxy-log"), strings.Join(s.events, ","))
}

const nextServicesFallback = "新引擎：见「新引擎服务」一段。"
const nextServicesNonPlay = "新引擎代理诊断仅支持 Play 实例；未读取代理文件。"

func (c *collector) nextServiceDiagnostics(liveDir, name, serial string, play, configuredProxy bool) error {
	var s nextServiceSnapshot
	var ok bool
	if play {
		var out nextServicesOutput
		cmd := "su 0 sh -c " + shellQuote(nextServicesProbe)
		res, err := c.liveAdb(name, serial, 5*time.Second, &out, "shell", cmd)
		if err != nil {
			return nil // existing ownership gate discarded this read
		}
		if !res.TimedOut && res.ExitCode == 0 && !out.overflow {
			s, ok = readNextServiceSnapshot(out.buf.String())
		}
		c.L("  新引擎服务：保活开启时，没有后台清理进程是正常的。")
		if !ok {
			c.L("  新引擎服务：未能读取当前开机的模块状态（可能没有可用的 KernelSU 或模块）。")
		} else {
			c.L(fmt.Sprintf("  新引擎服务：本次开机 ID %s；见 %s。", s.boot, "live/"+name+"-next-services.txt"))
			data := fmt.Sprintf("boot_id=%s\nservice-proxy.ready=%s\nservice-cleanup.ready=%s\nservice-proxy.log-result=%s\nservice-cleanup.log-result=%s\n",
				s.boot, s.field("proxy"), s.field("cleanup"), s.field("writer-proxy"), s.field("writer-cleanup"))
			data += "keepalive: no cleanup watcher is normal when keepalive is enabled.\n"
			if err := os.WriteFile(filepath.Join(liveDir, name+"-next-services.txt"), []byte(data+s.proxySummary()), 0o600); err != nil {
				return err
			}
		}
	} else if configuredProxy {
		c.L("  新引擎服务：仅支持新引擎 Play 实例；未读取代理文件。")
		return os.WriteFile(filepath.Join(liveDir, name+"-app-proxy.txt"), []byte(i18n.T(nextServicesNonPlay)+"\n"), 0o600)
	}
	if !configuredProxy {
		return nil
	}
	data := i18n.T(nextServicesFallback) + "\n"
	if ok && s.field("proxy-dir") == "present" && (s.field("proxy-state") == "present" || s.field("proxy-log") == "present") {
		data = s.proxySummary()
		c.L("  app-proxy：已记录新引擎代理的脱敏状态。")
	} else {
		c.L("  app-proxy：新引擎：见「新引擎服务」一段。")
	}
	return os.WriteFile(filepath.Join(liveDir, name+"-app-proxy.txt"), []byte(data), 0o600)
}
