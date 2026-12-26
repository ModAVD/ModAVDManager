package gpudriver

import "testing"

func TestRefuse(t *testing.T) {
	for _, c := range []struct {
		vendor, raw   uint32
		card, message string
	}{
		{NVIDIA, 526<<22 | 47<<14, "NVIDIA GeForce GTX 750 Ti", "NVIDIA GeForce GTX 750 Ti 的显卡驱动过旧（当前 526.47），需要更新到 553.35 或以上"},
		{Intel, 101<<14 | 4091, "Intel(R) Iris(R) Xe Graphics", "Intel(R) Iris(R) Xe Graphics 的显卡驱动过旧（当前 101.4091），需要更新到 101.4255 或以上"},
		{AMD, 2<<22 | 204, "AMD Radeon RX 580", "AMD Radeon RX 580 的显卡驱动过旧，需要更新到 Adrenalin 22.2.1 或以上"},
		{Intel, 101<<14 | 2145, "Intel(R) UHD Graphics 630", "显卡 Intel(R) UHD Graphics 630 过旧，更新驱动也达不到要求"},
	} {
		if got := Refuse(c.vendor, c.card, c.raw).Message(); got != c.message {
			t.Errorf("got %q, want %q", got, c.message)
		}
	}
	for vendor, cards := range map[uint32]map[string]bool{
		NVIDIA: {"NVIDIA GeForce GTX 660 Ti": true, "GeForce GTX 780 Ti": true, "NVIDIA GeForce GT 730": true, "NVIDIA GeForce GTX TITAN Black": true,
			"NVIDIA GeForce GTX 745": false, "NVIDIA GeForce GTX 750": false, "NVIDIA GeForce GTX 1060 6GB": false, "NVIDIA GeForce GT 1030": false,
			"NVIDIA GeForce GTX TITAN X": false, "NVIDIA GeForce GTX 1650": false, "NVIDIA GeForce RTX 4060": false},
		AMD: {"AMD Radeon R9 200 Series": true, "AMD Radeon HD 7900 Series": true, "AMD Radeon (TM) R9 Fury Series": true,
			"Radeon RX 580 Series": false, "AMD Radeon(TM) Vega 8 Graphics": false, "AMD Radeon RX 6600": false},
		Intel: {"Intel(R) HD Graphics 530": true, "Intel(R) UHD Graphics 620": true, "Intel(R) Iris(R) Plus Graphics": true,
			"Intel(R) UHD Graphics 770": false, "Intel(R) UHD Graphics": false, "Intel(R) Arc(TM) A750 Graphics": false},
	} {
		for card, hopeless := range cards {
			if got := Refuse(vendor, card, 1).Required == ""; got != hopeless {
				t.Errorf("%s: no driver is new enough = %t, want %t", card, got, hopeless)
			}
		}
	}
}
