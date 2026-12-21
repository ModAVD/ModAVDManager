package keymap

import (
	"slices"
	"sort"
)

type ldMacro struct {
	features, references []string
	refLines             []int
	diagnostics          []VendorDiagnostic
	timeline             []VendorMacroStep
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

// Report the first input requirement that prevents a direct conversion.
// Callers referencing this control report it at their own reference line.
func (p ldProgram) inputRequirement() VendorDiagnostic {
	if len(p.diagnostics) != 0 {
		return VendorDiagnostic{}
	}
	for _, phase := range [][]ldInstruction{p.down, p.up} {
		for _, ins := range phase {
			switch {
			case ins.slot != 0:
				return VendorDiagnostic{Line: ins.line, Code: "unmapped_contact_slots"}
			case ins.key == "MouseLeft" || ins.op == "type=lbutton":
				return VendorDiagnostic{Line: ins.line, Code: "unmapped_cursor_input"}
			}
		}
	}
	return VendorDiagnostic{}
}

// Keep explicit waits, including consecutive and trailing ones. A release
// starts a new clock, even if the press phase is still running.
func (p ldProgram) timeline() []VendorMacroStep {
	if len(p.diagnostics) != 0 {
		return nil
	}
	var steps []VendorMacroStep
	appendPhase := func(phase string, instructions []ldInstruction) {
		offset := 0
		for _, ins := range instructions {
			switch ins.op {
			case "size", "ondown", "onup":
				continue
			}
			step := VendorMacroStep{
				Line: ins.line, Phase: phase, OffsetMS: offset, Op: ins.op,
				Key: ins.key, Slot: ins.slot, From: ins.from, To: ins.to,
			}
			if ins.op == "wait" {
				step.WaitMS = *ins.durationMS
				offset += step.WaitMS
			} else if ins.op == "touch" && ins.durationMS != nil {
				step.TouchTimeMS = *ins.durationMS
			}
			steps = append(steps, step)
		}
	}
	appendPhase("down", p.down)
	appendPhase("up", p.up)
	return steps
}

// analyzeLDMacro projects the ordered source program into the vendor preview.
func analyzeLDMacro(p ldProgram, view Viewport) ldMacro {
	m := ldMacro{diagnostics: slices.Clone(p.diagnostics), timeline: p.timeline()}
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
		m.classifyKeyPair(len(up) != 0)
	}
	// Keep the measured two-point shape for the existing timing and geometry diagnostics.
	if len(up) == 0 && len(down) == 3 && down[0].plainTouch() && down[1].op == "wait" && down[1].durationMS != nil && down[2].plainTouch() &&
		len(p.down) > 0 && p.down[0].op == "size" && p.down[0].size != nil {
		basis := p.down[0].size
		m.twoTap = &ldTwoTap{width: basis.Width, height: basis.Height, start: *down[0].from, end: *down[2].from, wait: *down[1].durationMS}
	}
	return m
}

func (m *ldMacro) classifyKeyPair(hasReleasePhase bool) {
	if len(m.timeline) != 2 {
		return
	}
	start, end := m.timeline[0], m.timeline[1]
	if start.Phase != "down" || start.Op != "key-down" || end.Op != "key-up" ||
		start.Key == "MouseLeft" || start.Key != end.Key {
		return
	}
	if end.Phase == "up" {
		m.aliasKey = start.Key
	} else if !hasReleasePhase {
		m.pulseKey = start.Key
	}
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
