package guesttune

import (
	"context"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/jsonord"
)

// The API 37 Play image advertises UWB but -no-netsim leaves it without a
// HAL. "cmd uwb status" reports disabled even while system_server waits
// for that HAL. And dumpsys reflects the change before Android writes it
// to disk, so a quick shutdown can lose it. Confirm the switch on a fresh
// boot, before sending any command that changes it (ModAVD/ModAVD#890).
const disableNextUWB = "if dumpsys uwb | grep -qF settings_toggle=false; then echo saved; " +
	"else cmd uwb disable-uwb && echo requested; fi"

// SetupNextUWB sets the default once, including on older instances. Leave
// later user changes alone and retry an unconfirmed setting on a fresh boot.
func (m Service) SetupNextUWB(ctx context.Context, i int) {
	const key = "uwbDisabled"
	meta, err := m.Root.ReadInstanceMeta(i)
	if err != nil {
		m.Log.Warnf("实例 %d 没能读取 UWB 设置记录，下次开机重试: %v", i, err)
		return
	}
	if contract.JSONTruthy(meta.Get(key)) || ctx.Err() != nil {
		return
	}
	const timeout = 5 * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res := m.Shell(ctx, i, disableNextUWB, timeout)
	out := contract.LastNonEmptyLine(res.Out)
	if res.Code == 0 && out == "requested" {
		return
	}
	if res.Code != 0 || out != "saved" {
		m.Log.Warnf("实例 %d 未能确认 UWB 已关闭，下次开机重试（退出码 %d）", i, res.Code)
		return
	}
	if err := m.Root.EditInstanceMetaContext(ctx, i, func(meta *jsonord.Obj) error {
		meta.Set(key, jsonord.NewBool(true))
		return nil
	}); err != nil {
		m.Log.Warnf("实例 %d 已关闭 UWB，但没能保存记录，下次开机重试: %v", i, err)
	}
}
