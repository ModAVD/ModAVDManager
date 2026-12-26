// Package gpudriver says in words what to do about a graphics driver the new engine refuses.
//
// The engine asks for NVIDIA driver 553.35 and, on Windows, Vulkan 1.3.0 of AMD and 1.3.240 of Intel (goldfish
// emulator/launcher gpu_selection.cc, EvaluateDriverAndApiFloors; compare when the engine is rebuilt). People know
// their driver by its version, so the Vulkan versions are given as the first driver that has them, from the reports of
// vulkan.gpuinfo.org read on 2026-12-26:
//   - AMD: Adrenalin 22.2.1 is the first with Vulkan 1.3 (1.3.203; the driver before has 1.2.196).
//   - Intel: 31.0.101.4148 has 1.3.238, 31.0.101.4255 has 1.3.240.
//
// Some cards never get there, their last drivers being older: NVIDIA Fermi and Kepler (475.14), AMD GCN 1 to 3
// (Vulkan 1.2) and Intel's graphics of the 6th to 10th generation (1.3.215 up to 101.2145).
package gpudriver

import (
	"fmt"
	"regexp"
)

const (
	NVIDIA = 0x10de
	AMD    = 0x1002
	Intel  = 0x8086
)

var tooOldCards = map[uint32]*regexp.Regexp{
	NVIDIA: regexp.MustCompile(`(?i)\bGTX? ?[456]\d\d|\bGTX (?:760|770|780)|\bGT 7[1-4]0|\bGTX TITAN(?: Black| Z)?$`),
	AMD:    regexp.MustCompile(`(?i)\bHD [5678]\d{3}|\bR[579] (?:M?[23]\d\d|Fury)|\bR9 Nano`),
	Intel:  regexp.MustCompile(`(?i)\bU?HD Graphics P?[56]\d\d|\bIris(?:\(R\))? (?:Plus|Pro)`),
}

// Refusal is a driver below the engine's minimum.
type Refusal struct {
	Card     string
	Current  string // "" when the version people know cannot be told (AMD)
	Required string // "" when no driver of this card is new enough
}

// Refuse describes the refused driver of a card. raw is VkPhysicalDeviceProperties.driverVersion.
func Refuse(vendor uint32, card string, raw uint32) Refusal {
	r := Refusal{Card: card}
	switch vendor {
	case NVIDIA:
		r.Current, r.Required = fmt.Sprintf("%d.%02d", raw>>22, raw>>14&0xff), "553.35"
	case AMD:
		r.Required = "Adrenalin 22.2.1"
	case Intel:
		r.Current, r.Required = fmt.Sprintf("%d.%d", raw>>14, raw&0x3fff), "101.4255"
	}
	if old := tooOldCards[vendor]; old != nil && old.MatchString(card) {
		r.Required = ""
	}
	return r
}

// Message is one sentence: what is wrong, with the versions.
func (r Refusal) Message() string {
	switch {
	case r.Required == "":
		return fmt.Sprintf("显卡 %s 过旧，更新驱动也达不到要求", r.Card)
	case r.Current == "":
		return fmt.Sprintf("%s 的显卡驱动过旧，需要更新到 %s 或以上", r.Card, r.Required)
	}
	return fmt.Sprintf("%s 的显卡驱动过旧（当前 %s），需要更新到 %s 或以上", r.Card, r.Current, r.Required)
}

// Advice is what to do about it.
func (r Refusal) Advice() string {
	if r.Required == "" {
		return "请换用较新的显卡，或改用软件渲染（游戏会很卡），做法见 https://modavd.github.io/guide/faq#gpu-driver"
	}
	return "请前往显卡厂商官网下载最新驱动，安装后重启电脑再试"
}
