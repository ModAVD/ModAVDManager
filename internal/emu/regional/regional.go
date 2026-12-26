// Copyright 2026 jinghero. All rights reserved.

// Package regional manages per-instance Windows language and time-zone preferences,
// cold-launch receipts, and guest locale/timezone inspection.
package regional

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/guest"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	reg "modavd/internal/regional"
	"modavd/internal/root"
)

// KeepGuestTimeZoneEnv tells the emulator not to overwrite Android's time zone at boot.
const KeepGuestTimeZoneEnv = "MODAVD_KEEP_GUEST_TIMEZONE"

const statusAdbTimeout = contract.StatusAdbTimeout

// Config contains choices and the last language request, never live guest observations.
type Config struct {
	Language        string `json:"language"`
	TimeZone        string `json:"time_zone"`
	PendingLanguage string `json:"pending_language,omitempty"`
	LastLanguage    string `json:"last_language,omitempty"`
	PendingTimeZone bool   `json:"pending_time_zone,omitempty"`
	Error           string `json:"error,omitempty"`
}

// Guest reports live language and time zone read from a booted instance.
type Guest struct {
	Language string `json:"language"`
	TimeZone string `json:"time_zone"`
}

// Result is returned by `modavd regional`.
type Result struct {
	Index        int      `json:"index"`
	Supported    bool     `json:"supported"`
	Config       Config   `json:"config"`
	HostLanguage string   `json:"host_language,omitempty"`
	HostTimeZone string   `json:"host_time_zone,omitempty"`
	HostErrors   []string `json:"host_errors,omitempty"`
	Guest        *Guest   `json:"guest"`
	GuestError   string   `json:"guest_error,omitempty"`
}

// ConfigOf builds the metadata-only regional view for InstanceInfo.
func ConfigOf(meta *jsonord.Obj) *Config {
	if !root.CurrentPlatform().Windows() {
		return nil
	}
	cfg := &Config{Language: reg.Preserve, TimeZone: reg.Preserve}
	s, err := reg.Read(meta)
	if err != nil {
		cfg.Error = err.Error()
		return cfg
	}
	if s != nil {
		cfg.Language, cfg.TimeZone, cfg.LastLanguage = s.Language, s.TimeZone, s.LanguageApplied
		if s.LocaleRequest != nil {
			cfg.PendingLanguage = s.LocaleRequest.Locale
		}
		cfg.PendingTimeZone = s.TimeZoneRequest != ""
	}
	return cfg
}

// PropertyValue normalizes getprop / `settings get` unset sentinels ("null", "undefined").
func PropertyValue(v string) string {
	v = strings.TrimSpace(v)
	if v == "null" || v == "undefined" {
		return ""
	}
	return v
}

// ParseGuest reads the labeled language=/time_zone= property output from a guest.
func ParseGuest(out string) (*Guest, string) {
	values := map[string]string{}
	for _, line := range contract.OutputLines(out) {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			values[key] = PropertyValue(value)
		}
	}
	language, ok := values["language"]
	if _, hasZone := values["time_zone"]; !ok || !hasZone {
		return nil, "未能完整读取安卓的语言和时区设置"
	}
	language, _, _ = strings.Cut(language, ",")
	if language = strings.TrimSpace(language); language == "" {
		return nil, "客体语言读回为空"
	}
	return &Guest{Language: language, TimeZone: values["time_zone"]}, ""
}

// LiveInfo is the subset of InstanceInfo needed by Service.Read.
type LiveInfo struct {
	Config *Config
	Booted bool
	Busy   string
}

// Service manages regional metadata, launch receipts, and guest language/timezone calls.
type Service struct {
	Root             *root.Root
	Log              *logx.Logger
	RequireWindows   func() error
	HostLanguage     func() (string, error)
	HostTimeZone     func() (string, error)
	CheckInstance    func(i int) error
	ReadLiveInfo     func(ctx context.Context, i int) (LiveInfo, error)
	WriteFileReplace func(path string, data []byte, tag string) error
	Push             func(ctx context.Context, i int, local, remote string) bool
	Shell            func(ctx context.Context, i int, cmd string, timeout time.Duration) adb.Result
	Su               func(ctx context.Context, i int, cmd string, timeout time.Duration) adb.Result
}

func (s *Service) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

// ReadSettings loads instance i's regional settings from mas-avd.json.
func (s *Service) ReadSettings(i int) (*reg.Settings, error) {
	meta, err := s.Root.ReadMetadata()
	if err != nil {
		return nil, err
	}
	st, err := reg.Read(meta.Obj().Get("instances").Obj().Get(strconv.Itoa(i)).Obj())
	if err != nil {
		return nil, errs.WrapCause(errs.MetadataUnreadable, err, "实例 %d 的语言或时区设置无效：%s", i)
	}
	return st, nil
}

// Choices parses and validates language/time-zone inputs before editing files.
func (s *Service) Choices(language, zone *string) (l, z *string, request *reg.LocaleRequest, err error) {
	if language == nil && zone == nil {
		return
	}
	if err = s.RequireWindows(); err != nil {
		return nil, nil, nil, errs.New(errs.Unsupported, "实例语言/时区设置只支持 Windows")
	}
	if zone != nil {
		var value string
		value, err = reg.TimeZone(*zone)
		if err != nil {
			return
		}
		z = &value
	}
	if language != nil {
		var value string
		value, err = reg.Language(*language)
		if err != nil {
			return
		}
		l = &value
		if value != reg.Preserve {
			target := value
			if target == reg.Host {
				target, err = s.HostLanguage()
				if err != nil {
					err = errs.Wrap(errs.NotReady, err, "无法读取 Windows 显示语言").WithOutput(err.Error())
					return
				}
				target, err = reg.Language(target)
				if err != nil || target == reg.Host || target == reg.Preserve {
					err = errs.New(errs.NotReady, "Windows 返回的界面语言无效")
					return
				}
			}
			request, err = reg.NewLocaleRequest(target)
		}
	}
	return
}

// NewSettings constructs initial regional settings for a newly created instance.
func (s *Service) NewSettings(language, zone *string) (*reg.Settings, error) {
	if !root.CurrentPlatform().Windows() && language == nil && zone == nil {
		return nil, nil
	}
	host := reg.Host
	if language == nil {
		language = &host
	}
	if zone == nil {
		zone = &host
	}
	l, z, request, err := s.Choices(language, zone)
	if err != nil {
		return nil, err
	}
	zoneRequest, err := reg.NewRequestID()
	if err != nil {
		return nil, err
	}
	return &reg.Settings{Language: *l, TimeZone: *z, LocaleRequest: request, TimeZoneRequest: zoneRequest}, nil
}

// Save persists explicit regional changes under the instance config lock.
func (s *Service) Save(i int, language, zone *string, request *reg.LocaleRequest) error {
	var zoneRequest string
	if zone != nil {
		var err error
		if zoneRequest, err = reg.NewRequestID(); err != nil {
			return err
		}
	}
	l, err := s.Root.LockInstanceConfig(i)
	if err != nil {
		return err
	}
	defer l.Unlock()
	if err := s.CheckInstance(i); err != nil {
		return err
	}
	return s.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		st, err := reg.Read(meta)
		if err != nil {
			return err
		}
		if st == nil {
			st = &reg.Settings{Language: reg.Preserve, TimeZone: reg.Preserve}
		}
		if language != nil {
			st.Language, st.LocaleRequest = *language, request
		}
		if zone != nil {
			st.TimeZone, st.TimeZoneRequest = *zone, zoneRequest
		}
		st.Set(meta)
		return nil
	})
}

// LocaleBootPath returns the per-boot locale receipt path.
func (s *Service) LocaleBootPath(i int) string {
	return filepath.Join(s.Root.AvdHome(), "."+root.AvdName(i)+".locale")
}

// ZoneBootPath returns the per-boot timezone receipt path.
func (s *Service) ZoneBootPath(i int) string {
	return filepath.Join(s.Root.AvdHome(), "."+root.AvdName(i)+".timezone")
}

// Launch writes cold-boot receipts and computes emulator -timezone args / env overrides.
func (s *Service) Launch(i int) (args, env []string, err error) {
	if !root.CurrentPlatform().Windows() {
		return nil, nil, nil
	}
	st, err := s.ReadSettings(i)
	if err != nil {
		return nil, nil, err
	}
	if st != nil && st.LocaleRequest != nil {
		if err := s.WriteFileReplace(s.LocaleBootPath(i), []byte(st.LocaleRequest.ID), strconv.Itoa(os.Getpid())); err != nil {
			return nil, nil, err
		}
	} else {
		os.Remove(s.LocaleBootPath(i))
	}
	if st != nil && st.TimeZoneRequest != "" {
		if err := s.WriteFileReplace(s.ZoneBootPath(i), []byte(st.TimeZoneRequest), strconv.Itoa(os.Getpid())); err != nil {
			return nil, nil, err
		}
	} else {
		os.Remove(s.ZoneBootPath(i))
		env = []string{KeepGuestTimeZoneEnv + "=1"}
	}
	if st == nil || st.TimeZone == reg.Preserve {
		return nil, env, nil
	}
	zone := st.TimeZone
	if zone == reg.Host {
		zone, err = s.HostTimeZone()
		if err == nil {
			zone, err = reg.TimeZone(zone)
		}
		if err == nil && (zone == reg.Host || zone == reg.Preserve) {
			err = fmt.Errorf("宿主返回了无效时区 %q", zone)
		}
		if err != nil {
			s.log().Warnf("实例 %d 未能读取电脑时区，本次开机没有采用电脑时区", i)
			s.log().Infof("%s", errs.LogText(err))
			return nil, env, nil
		}
	}
	return []string{"-timezone", zone}, env, nil
}

// ApplyZoneOnce clears the time-zone request this boot carried (unless adopted).
func (s *Service) ApplyZoneOnce(i int, adopted bool) error {
	if !root.CurrentPlatform().Windows() || adopted {
		return nil
	}
	bootID, err := os.ReadFile(s.ZoneBootPath(i))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return s.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		current, err := reg.Read(meta)
		if err != nil || current == nil || current.TimeZoneRequest == "" || current.TimeZoneRequest != string(bootID) {
			return err
		}
		current.TimeZoneRequest = ""
		current.Set(meta)
		return nil
	})
}

// RunCommand invokes the guest regional helper via app_process.
func (s *Service) RunCommand(ctx context.Context, i int, request *reg.LocaleRequest) (map[string]string, error) {
	local, err := guest.LocalRegional(filepath.Join(os.TempDir(), "modavd-guest"))
	if err != nil {
		return nil, err
	}
	const remote = "/data/local/tmp/modavd-regional.dex"
	if !s.Push(ctx, i, local, remote) {
		return nil, fmt.Errorf("未能将语言设置组件复制到实例")
	}
	command := "env CLASSPATH=" + remote + " app_process / org.modavd.regional.Regional"
	if request != nil {
		command += " " + request.ID + " " + request.Locale
	}
	result := s.Su(ctx, i, command, 0)
	if result.Code != 0 {
		return nil, errs.Newf(errs.Internal, "实例 %d 未能完成语言设置", i).
			WithOutput(fmt.Sprintf("exit %d: %s", result.Code, contract.Tail(result.Out, 400))).WithAdvice("重新启动实例后再试")
	}
	values := map[string]string{}
	for _, line := range contract.OutputLines(result.Out) {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			values[key] = PropertyValue(value)
		}
	}
	if values["language"] == "" || values["time_zone"] == "" {
		return nil, fmt.Errorf("未能完整读取安卓的语言和时区设置")
	}
	return values, nil
}

// Apply applies a pending locale request carried by this cold boot (unless adopted).
func (s *Service) Apply(ctx context.Context, i int, adopted bool) error {
	if !root.CurrentPlatform().Windows() || adopted {
		return nil
	}
	st, err := s.ReadSettings(i)
	if err != nil || st == nil || st.LocaleRequest == nil {
		return err
	}
	request := st.LocaleRequest
	bootID, err := os.ReadFile(s.LocaleBootPath(i))
	if err != nil {
		return err
	}
	if string(bootID) != request.ID {
		return nil
	}
	values, err := s.RunCommand(ctx, i, request)
	if err != nil {
		return err
	}
	if values["applied"] != request.ID {
		return fmt.Errorf("尚未确认安卓已应用所选语言")
	}
	return s.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		current, err := reg.Read(meta)
		if err != nil {
			return err
		}
		if current != nil && current.LocaleRequest != nil && current.LocaleRequest.ID == request.ID {
			current.LocaleRequest = nil
			current.LanguageApplied = request.Locale
			current.Set(meta)
		}
		return nil
	})
}

// Read returns configured, host, and (when booted and idle) live guest regional values.
func (s *Service) Read(ctx context.Context, i int) (*Result, error) {
	in, err := s.ReadLiveInfo(ctx, i)
	if err != nil {
		return nil, err
	}
	result := &Result{Index: i, Supported: root.CurrentPlatform().Windows()}
	if !result.Supported {
		return result, nil
	}
	result.Config = *in.Config
	if result.HostLanguage, err = s.HostLanguage(); err != nil {
		result.HostErrors = append(result.HostErrors, err.Error())
	}
	if result.HostTimeZone, err = s.HostTimeZone(); err != nil {
		result.HostErrors = append(result.HostErrors, err.Error())
	}
	if in.Booted && in.Busy == "" {
		res := s.Shell(ctx, i, `echo "language=$(getprop persist.sys.locale "$(getprop ro.product.locale)")"; `+
			`echo "time_zone=$(getprop persist.sys.timezone)"`, statusAdbTimeout)
		if res.Code != 0 {
			result.GuestError = "客体语言/时区读取失败: " + contract.Tail(res.Out, 400)
		} else {
			result.Guest, result.GuestError = ParseGuest(res.Out)
		}
	}
	return result, nil
}
