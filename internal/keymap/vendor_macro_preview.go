package keymap

import (
	"bytes"
	"io"
	"unicode/utf8"
)

// PreviewLDPlayerMacro accepts the body of one LDPlayer macro, never a
// runnable exchange. Without the source profile there is no trigger, layout
// or reference target to authorize a conversion or a draft.
func PreviewLDPlayerMacro(in io.Reader) (VendorPreview, error) {
	const limit = 64 << 10
	b, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || len(b) > limit || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return VendorPreview{}, invalid("macro", "请提供不超过 64 KiB 的 UTF-8 雷电宏文本")
	}
	b = bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})
	if len(bytes.TrimSpace(b)) == 0 {
		return VendorPreview{}, invalid("macro", "请粘贴雷电宏文本")
	}
	p := parseLDMacro(string(b))
	m := &ldMacroControl{program: p, requirement: p.inputRequirement(), triggerIssue: VendorUnsupportedTrigger}
	input := vendorProfile{controls: []vendorControl{{kind: "ClassKeyboardMacros", macro: m}}}
	if len(p.down) > 0 && p.down[0].size != nil && validViewport(*p.down[0].size) {
		input.viewport = *p.down[0].size
	}
	return buildVendorPreview(VendorLDPlayer, FamilyLDPlayerMacro, input, Capabilities{})
}

// Mark references into a cycle, including chains leading into it. Visit
// only unique, primary macro keys. An ambiguous or missing key has its own
// diagnostic and must never be resolved by source order.
func (keys vendorKeyIndex) macroCycles(controls []vendorControl) map[int]bool {
	cyclic := map[int]bool{}
	var visit func(int) bool
	visit = func(n int) bool {
		if v, seen := cyclic[n]; seen {
			return v
		}
		m := controls[n-1].macro
		if m == nil || len(m.program.diagnostics) != 0 {
			return false
		}
		// A second visit before the current path is finished closes a cycle.
		cyclic[n] = true
		for _, phase := range [][]ldInstruction{m.program.down, m.program.up} {
			for _, step := range phase {
				if step.key == "" || step.key == "MouseLeft" || keys.counts[step.key] != 1 {
					continue
				}
				target := keys.ownerRows[step.key]
				if controls[target-1].key == step.key && visit(target) {
					return true
				}
			}
		}
		cyclic[n] = false
		return false
	}
	for key, n := range keys.ownerRows {
		if keys.counts[key] == 1 && controls[n-1].key == key {
			visit(n)
		}
	}
	return cyclic
}
