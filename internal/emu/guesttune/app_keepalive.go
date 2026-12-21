// Copyright 2026 jinghero
package guesttune

import (
	"context"
	"modavd/internal/emu/contract"
	"strconv"

	"modavd/internal/guest"
	"modavd/internal/jsonord"
)

const AppKeepaliveKey = "appKeepalive"

// Keep background apps if an existing setting cannot be interpreted. An absent
// setting is the supported legacy configuration and uses the default (off).
func KeepBackgroundApps(meta *jsonord.Obj) bool {
	field := meta.Get(AppKeepaliveKey)
	on, valid := field.BoolVal()
	return on || (field != nil && !valid)
}

func (s *Service) SetupAppKeepalive(ctx context.Context, i int) {
	meta, err := s.Root.ReadMetadata()
	if err != nil {
		s.Log.Warnf("实例 %d 无法读取应用保活设置，跳过后台应用清理: %v", i, err)
		return
	}
	mode := "off"
	if KeepBackgroundApps(meta.Obj().Get("instances").Obj().Get(strconv.Itoa(i)).Obj()) {
		mode = "on"
	}
	if script, ok := s.PushGuestScript(ctx, i, guest.AppKeepalive); ok {
		if result := s.Shell(ctx, i, "sh "+script+" daemon "+mode, 0); result.Code != 0 {
			s.Log.Warnf("实例 %d 后台应用清理未启动: %s", i, contract.Tail(result.Out, 300))
		}
	}
}
