package guestpatch

import "modavd/internal/playstore"

// Play r08, build ID 680306bd80d31e666057768b114568e8. The encoder now
// lives in the HAL. Mesa already picks the core template updater for both
// names and the rollover loops use the reset index. Do not port those edits.
//
// on_vkBindImageMemory and on_vkBindImageMemory2 still read the memory
// and image maps (+0x460, +0x4b0) without the recursive mutex at this+0x10
// used by register/unregister (0x167fe8, 0x1681d6, 0x16c1df, 0x16c37c).
// Lock just the lookups, never the encoder: the latter can deadlock.
func playVulkan() PlayLibrary {
	const canary = "64488b042528000000"
	return PlayLibrary{
		Source: playstore.File{Name: "vulkan.ranchu.so", Partition: "vendor", Path: "lib64/hw/vulkan.ranchu.so",
			Size: 2901016, SHA256: "dedc4bd3b36fe35084e8ee72787e22d1fbab9caccb14729f7825ce6d7e3133dc"},
		GuestPath: "/vendor/lib64/hw/vulkan.ranchu.so",
		FixSHA256: "f65688a808a7922172f4703ad55010bc745d5c24fe5bfc4f1d6aeb3ad26bc229",
		edits: []playEdit{
			// Reserve 16 bytes at the bottom of each RBP-based frame.
			// Replace each canary load by clc (enter) / stc (leave),
			// call 0x1d3b30, nop. Both the -2 and success exits unlock
			// before checking the canary, well before either tail jump.
			{0x178b1d, "4883ec28", "4883ec38"},
			{0x178b2d, canary, "f8e8fdaf05000f1f00"},
			{0x178d36, canary, "f9e8f4ad05000f1f00"},
			{0x178d4a, "4883c428", "4883c438"},
			{0x178d59, canary, "f9e8d1ad05000f1f00"},
			{0x178d7f, "4883c428", "4883c438"},

			{0x178dad, "4883ec68", "4883ec78"},
			{0x178db1, canary, "f8e879ad05000f1f00"},
			{0x1790ac, canary, "f9e87eaa05000f1f00"},
			{0x1790c0, "4883c468", "4883c478"},
			{0x1790cf, canary, "f9e85baa05000f1f00"},
			{0x1790f0, "4883c468", "4883c478"},

			// Reuse the private BindImageMemory2KHR wrapper after
			// redirecting its only address reference below. Keep its
			// prologue, callee saves, frame metadata and pops in place.
			// The prologue's push/mov do not disturb carry. The six
			// extra pushes preserve all integer arguments and alignment;
			// [rbp+16] is the new slot in the caller, not a local here.
			{0x1d3b3b,
				"4889d34189f64989ff488d3576baedff31c0e83eeff9ff4c8d25779b0e0041ff" +
					"14244889c741ff542408498bb7f82b00004889c74489f24889d941b801000000",
				"5756525141504151" + // save rdi, rsi, rdx, rcx, r8, r9
					"720f" + // jc leave
					"48897d10488d7f10e8fe170d00eb0d" + // save this; lock@plt 0x2a5350; jmp done
					"488b7d10488d7f10e8ff170d00" + // leave: reload this; unlock@plt 0x2a5360
					"41594158595a5e5f" + canary + "660f1f840000000000"}, // done: restore; original load; nop
			{0x1d3b83, "e938a5feff", "c3cccccccc"}, // return instead of tail-calling the KHR encoder

			// RELR addend: indices 202/203 share Mesa slot 196, first
			// non-null wins. Make both explicitly use the same core
			// entry (0x1cf260, same signature). No dynamic symbol or
			// direct call to 0x1d3b30 exists in this build.
			{0x2ab738, "303b1d0000000000", "60f21c0000000000"},
		},
	}
}
