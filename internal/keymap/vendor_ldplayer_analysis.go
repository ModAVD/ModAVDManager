package keymap

import (
	"slices"
	"sort"
)

type ldMacro struct {
	features, references []string
	refLines             []int
	diagnostics          []VendorDiagnostic
	aliasKey             string
	pulseKey             string
	basis                *Viewport
	twoTap               *ldTwoTap
	sourcePoint          *[2]int
	singleTap            *ldInstruction
}

type ldTwoTap struct {
	width, height int
	start, end    [2]int
	wait          int
}

func (m *ldMacro) feature(name string) {
	if !slices.Contains(m.features, name) {
		m.features = append(m.features, name)
	}
}

func (m *ldMacro) report(line int, code string) {
	m.diagnostics = append(m.diagnostics, VendorDiagnostic{Line: line, Code: code})
}

// analyzeLDMacro projects the ordered source program into the vendor preview.
func analyzeLDMacro(p ldProgram, view Viewport) ldMacro {
	m := ldMacro{diagnostics: slices.Clone(p.diagnostics)}
	down, up := p.down, p.up
	if len(down) > 0 && down[0].op == "size" {
		if size := down[0].size; size != nil && validViewport(*size) {
			m.basis = size
		}
		down = down[1:]
	}
	if len(down) > 0 && down[0].effectiveOp() == "ondown" {
		down = down[1:]
	}
	// A single two-coordinate touch can be projected into the source canvas.
	// Android display overrides can crop that canvas afterwards.
	singleTouch := len(up) == 0 && len(down) == 1 && down[0].op == "touch" && down[0].from != nil && down[0].to == nil
	var touches, waits int
	var seenSize bool
	for _, phase := range [][]ldInstruction{p.down, p.up} {
		for _, ins := range phase {
			switch ins.effectiveOp() {
			case "size":
				seenSize = true
			case "onup":
				m.feature("key_release")
			case "touch":
				touches++
			case "wait":
				waits++
			case "mouse-move", "type=lbutton":
				m.feature("mouse_input")
			case "press-N":
				m.feature("multi_touch")
			case "key", "key-down", "key-up":
				switch ins.key {
				case "":
				case "MouseLeft":
					m.feature("mouse_input")
				default:
					m.feature("key_reference")
					if !slices.Contains(m.references, ins.key) {
						m.references = append(m.references, ins.key)
						m.refLines = append(m.refLines, ins.line)
					}
				}
			}
			if ins.op == "touch" || ins.op == "press-N" || ins.op == "mouse-move" {
				m.checkCoordinates(ins, seenSize, view, singleTouch && ins.durationMS == nil)
			}
		}
	}
	if touches > 1 && waits > 0 {
		m.feature("tap_sequence")
	} else if touches > 0 {
		m.feature("fixed_point")
	}
	sort.SliceStable(m.diagnostics, func(i, j int) bool { return m.diagnostics[i].Line < m.diagnostics[j].Line })

	if len(m.diagnostics) == 0 {
		if singleTouch {
			xy := down[0].from
			m.sourcePoint = &[2]int{xy[0] * view.Width / m.basis.Width, xy[1] * view.Height / m.basis.Height}
			m.singleTap = &down[0]
		}
		if len(down) == 1 && len(up) == 2 && down[0].op == "key-down" && up[1].op == "key-up" &&
			down[0].key != "MouseLeft" && down[0].key == up[1].key {
			m.aliasKey = down[0].key
		}
		if len(down) == 2 && len(up) == 0 && down[0].op == "key-down" && down[1].op == "key-up" &&
			down[0].key != "MouseLeft" && down[0].key == down[1].key {
			m.pulseKey = down[0].key
		}
	}
	// Keep the measured two-point shape for the existing timing and geometry diagnostics.
	if len(up) == 0 && len(down) == 3 && down[0].plainTouch() && down[1].op == "wait" && down[1].durationMS != nil && down[2].plainTouch() &&
		len(p.down) > 0 && p.down[0].op == "size" && p.down[0].size != nil {
		basis := p.down[0].size
		m.twoTap = &ldTwoTap{width: basis.Width, height: basis.Height, start: *down[0].from, end: *down[2].from, wait: *down[1].durationMS}
	}
	return m
}

func (ins ldInstruction) plainTouch() bool {
	return ins.op == "touch" && ins.from != nil && ins.to == nil && ins.durationMS == nil
}

func (m *ldMacro) checkCoordinates(ins ldInstruction, seenSize bool, view Viewport, singleTouch bool) {
	if !seenSize {
		m.report(ins.line, "missing_size")
		return
	}
	basis := m.basis
	if basis == nil {
		return
	}
	if !validViewport(view) {
		m.report(ins.line, "unknown_viewport")
	} else if !singleTouch {
		if basis.Width*view.Height != view.Width*basis.Height {
			m.report(ins.line, "unverified_aspect_ratio")
		} else if basis.Width != view.Width {
			m.report(ins.line, "unverified_size")
		}
	}
	for _, pt := range []*[2]int{ins.from, ins.to} {
		if pt != nil && (pt[0] >= basis.Width || pt[1] >= basis.Height) {
			m.report(ins.line, "invalid_geometry")
			return
		}
	}
}
