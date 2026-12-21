package disk

import (
	"context"
	"fmt"
	"modavd/internal/emu/contract"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

const (
	AutoTrimInterval     = 24 * time.Hour
	autoTrimProbeTimeout = 10 * time.Second
	AutoTrimTimeout      = 30 * time.Second
	DiskTrimAtKey        = "diskTrimAt"
)

// ShouldAutoTrim reports whether an automatic post-boot trim is due.
func ShouldAutoTrim(lastUnix, nowUnix int64) bool {
	if lastUnix <= 0 || nowUnix < lastUnix {
		return true
	}
	return time.Duration(nowUnix-lastUnix)*time.Second >= AutoTrimInterval
}

// WriteDiskTrimAt stores the last trim timestamp in instance metadata.
func (s *Service) WriteDiskTrimAt(ctx context.Context, i int, unix int64) error {
	return s.writeDiskTrimAt(ctx, i, unix)
}

func (s *Service) writeDiskTrimAt(ctx context.Context, i int, unix int64) error {
	return s.Root.EditInstanceMetaContext(ctx, i, func(meta *jsonord.Obj) error {
		meta.Set(DiskTrimAtKey, jsonord.NewInt(unix))
		return nil
	})
}

type noAutoTrimKey struct{}

// WithoutAutoTrim tags ctx so after-boot leaves automatic trim to the caller (e.g. DiskReclaim).
func WithoutAutoTrim(ctx context.Context) context.Context {
	return context.WithValue(ctx, noAutoTrimKey{}, true)
}

// AutoTrimOff reports whether ctx opts out of after-boot automatic trim.
func AutoTrimOff(ctx context.Context) bool {
	off, _ := ctx.Value(noAutoTrimKey{}).(bool)
	return off
}

// AutoTrim triggers a best-effort automatic trim when not adopted or opted out.
func (s *Service) AutoTrim(ctx context.Context, i int, adopted bool) {
	if AutoTrimOff(ctx) {
		return
	}
	if !adopted {
		s.TryAutoTrim(ctx, i, false)
	}
}

// AutoTrimSkipped reports whether this boot skips automatic trim (first boot or create boot).
func (s *Service) AutoTrimSkipped(i int, firstBoot bool) bool {
	return firstBoot || (s.CreateBoot != nil && s.CreateBoot(i))
}

// TryAutoTrim runs the best-effort daily trim attempt on instance i.
func (s *Service) TryAutoTrim(ctx context.Context, i int, afterBridge bool) {
	defer func() {
		if r := recover(); r != nil {
			s.log().Warnf("实例 %d 开机后自动回收磁盘空间出错，已跳过: %v", i, r)
		}
	}()
	if ctx.Err() != nil || s.Root == nil {
		return
	}
	in, err := avd.Get(s.Root, i)
	if err != nil {
		return
	}
	meta := s.Root.InstanceMeta(i)
	if s.SkipStep(in, func(d engine.DiskOps) bool { return d.Trim }, "开机后自动回收磁盘空间") {
		return
	}
	last, _ := meta.Get(DiskTrimAtKey).Int()
	if !ShouldAutoTrim(last, time.Now().Unix()) {
		return
	}
	state, _ := meta.Get("creationState").Str()
	if afterBridge {
		if state != "creating" || last > 0 {
			return
		}
	} else if last <= 0 && root.CurrentPlatform().Windows() && (state == "creating" || state == "failed") {
		cfg, _ := avd.ReadIni(avd.ConfigPath(s.Root, i))
		if s.BridgeWanted != nil && s.BridgeWanted(i, cfg) {
			return
		}
	}
	maxBytes, ok := s.ProbeDiscardMax(ctx, i, in.Engine, autoTrimProbeTimeout)
	if ctx.Err() != nil {
		return
	}
	if !ok || maxBytes <= 0 {
		if in.Engine == engine.Next {
			s.log().Debugf("实例 %d 的 /data 未报告可用的 discard，跳过自动回收", i)
		} else {
			s.log().Debugf("实例 %d 数据盘没有 discard（旧版模拟器），不自动回收磁盘空间", i)
		}
		return
	}
	started := time.Now()
	res := s.RunIdleMaint(ctx, i, AutoTrimTimeout)
	if ctx.Err() != nil {
		return
	}
	if res.Code == 0 {
		s.log().Infof("实例 %d 开机后自动回收磁盘空间完成：命令往返 %.1f 秒，客体回收在后台继续", i, time.Since(started).Seconds())
	} else {
		s.log().Warnf("实例 %d 开机后自动回收磁盘空间失败：%.0f 小时后再试；%s", i, AutoTrimInterval.Hours(),
			contract.OrText(contract.Tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
	}
	writeCtx := context.Background()
	if afterBridge {
		writeCtx = ctx
	}
	if err := s.writeDiskTrimAt(writeCtx, i, time.Now().Unix()); err != nil {
		s.log().Warnf("实例 %d 记不下这次自动回收的时间（下次开机会再回收一次）: %v", i, err)
	}
}
