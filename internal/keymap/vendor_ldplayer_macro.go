package keymap

import (
	"slices"
	"strconv"
	"strings"
)

type ldMacro struct {
	features, references []string
	refLines             []int
	diagnostics          []VendorDiagnostic
	aliasKey             string
	basis                *Viewport
	twoTap               *ldTwoTap
	sourcePoint          *[2]int
}

type ldTwoTap struct {
	width, height int
	start, end    [2]int
	wait          int
}

type ldInstruction struct {
	op      string
	line    int
	key     string
	numbers []int
}

func (m *ldMacro) feature(name string) {
	if !slices.Contains(m.features, name) {
		m.features = append(m.features, name)
	}
}

func (m *ldMacro) report(line int, code string) {
	m.diagnostics = append(m.diagnostics, VendorDiagnostic{Line: line, Code: code})
}

// A KMP can use bare CR, LF or CRLF. Keep source line numbers across blank lines.
func parseLDMacro(source string, view Viewport) ldMacro {
	var m ldMacro
	var program []ldInstruction
	var seenSize, seenUp bool
	var touches, waits, actions int
	for line := 1; source != ""; line++ {
		text := source
		if end := strings.IndexAny(source, "\r\n"); end >= 0 {
			rest := source[end+1:]
			if source[end] == '\r' {
				rest = strings.TrimPrefix(rest, "\n")
			}
			text, source = source[:end], rest
		} else {
			source = ""
		}
		text = strings.Trim(text, " \t")
		if text == "" {
			continue
		}
		ins, issue := parseLDInstruction(text, line)
		if ins.op != "size" && ins.op != "ondown" && ins.op != "onup" {
			actions++
		}
		// Bound malformed directives as well as executable instructions.
		if actions > maxSequenceSteps || len(program) >= maxSequenceSteps+3 {
			m.report(line, "too_many_instructions")
			break
		}
		if issue != "" {
			m.report(line, issue)
		}
		switch ins.op {
		case "size":
			switch {
			case seenSize:
				m.report(line, "duplicate_size")
			case len(program) != 0:
				m.report(line, "misplaced_size")
			}
			if len(ins.numbers) == 2 {
				basis := Viewport{Width: ins.numbers[0], Height: ins.numbers[1]}
				if !validViewport(basis) {
					m.report(line, "invalid_size")
				} else if len(program) == 0 {
					m.basis = &basis
				}
			}
			seenSize = true
		case "ondown":
			if len(program) != 0 && !(len(program) == 1 && program[0].op == "size") {
				m.report(line, "misplaced_ondown")
			}
		case "onup":
			if seenUp {
				m.report(line, "duplicate_onup")
			}
			seenUp = true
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
					m.refLines = append(m.refLines, line)
				}
			}
		}
		if ins.op == "touch" || ins.op == "press-N" || ins.op == "mouse-move" {
			m.checkCoordinates(ins, seenSize, view)
		}
		program = append(program, ins)
	}
	if touches > 1 && waits > 0 {
		m.feature("tap_sequence")
	} else if touches > 0 {
		m.feature("fixed_point")
	}
	m.match(program, view)
	return m
}

func parseLDInstruction(text string, line int) (ldInstruction, string) {
	var words [6]string // touch x1 y1 x2 y2 time is the longest form
	count := 0
	for word := range strings.FieldsFuncSeq(text, func(r rune) bool { return r == ' ' || r == '\t' }) {
		if count == len(words) {
			return ldInstruction{op: words[0], line: line}, "invalid_arguments"
		}
		words[count] = word
		count++
	}
	ins := ldInstruction{op: words[0], line: line}
	args := words[1:count]
	switch ins.op {
	case "key-down", "key-up", "key":
		if len(args) != 1 {
			return ins, "invalid_arguments"
		}
		ins.key = ldMacroKeyName(args[0])
		if ins.key == "" {
			return ins, "unknown_key"
		}
		return ins, ""
	case "ondown", "onup", "release", "type=lbutton":
		if len(args) != 0 {
			return ldInstruction{line: line}, "invalid_arguments"
		}
		return ins, ""
	case "size", "mouse-move":
		if len(args) != 2 {
			return ins, "invalid_arguments"
		}
	case "touch":
		if len(args) < 2 || len(args) > 5 {
			return ins, "invalid_arguments"
		}
	case "wait":
		if len(args) != 1 {
			return ins, "invalid_arguments"
		}
	default:
		slot, numbered := strings.CutPrefix(ins.op, "press-")
		if !numbered {
			return ins, "unknown_instruction"
		}
		if n, err := strconv.ParseUint(slot, 10, 31); err != nil || n == 0 || len(args) != 2 {
			return ins, "invalid_arguments"
		}
		// Numbered contacts are recognized for preview only.
		ins.op = "press-N"
	}
	numbers := make([]int, 0, len(args))
	for _, arg := range args {
		n, err := strconv.ParseUint(arg, 10, 31)
		if err != nil {
			return ins, "invalid_arguments"
		}
		numbers = append(numbers, int(n))
	}
	ins.numbers = numbers
	if (ins.op == "wait" || ins.op == "touch" && len(numbers)%2 != 0) && !duration(numbers[len(numbers)-1]) {
		return ins, "invalid_duration"
	}
	return ins, ""
}

func ldMacroKeyName(word string) string {
	if len(word) == 1 {
		vk := int(word[0])
		switch {
		case vk >= 'a' && vk <= 'z':
			vk -= 'a' - 'A'
		case vk == '[':
			return "BracketLeft"
		case vk == ']':
			return "BracketRight"
		case !(vk >= 'A' && vk <= 'Z' || vk >= '0' && vk <= '9'):
			return ""
		}
		return ldPlayerDisplayKey(vk)
	}
	// EqualFold also folds certain non-ASCII characters to ASCII.
	for i := range len(word) {
		if word[i] >= 0x80 {
			return ""
		}
	}
	switch {
	case strings.EqualFold(word, "space"):
		return "Space"
	case strings.EqualFold(word, "lbutton"):
		return "MouseLeft"
	}
	return ""
}

func (m *ldMacro) checkCoordinates(ins ldInstruction, seenSize bool, view Viewport) {
	if !seenSize {
		m.report(ins.line, "missing_size")
		return
	}
	basis := m.basis
	if basis == nil {
		return // already reported on the size declaration
	}
	if !validViewport(view) {
		m.report(ins.line, "unknown_viewport")
	} else if basis.Width*view.Height != view.Width*basis.Height {
		m.report(ins.line, "unverified_aspect_ratio")
	} else if basis.Width != view.Width {
		m.report(ins.line, "unverified_size")
	}
	for i := 0; i+1 < len(ins.numbers); i += 2 {
		if ins.numbers[i] >= basis.Width || ins.numbers[i+1] >= basis.Height {
			m.report(ins.line, "invalid_geometry")
			return
		}
	}
}

func (m *ldMacro) match(program []ldInstruction, view Viewport) {
	var size []int
	if len(program) > 0 && program[0].op == "size" {
		size = program[0].numbers
		program = program[1:]
	}
	if len(program) > 0 && program[0].op == "ondown" {
		program = program[1:]
	}
	// Project only the documented two-coordinate touch into the KMP canvas.
	// The guest can crop that canvas after an Android display override.
	if len(program) == 1 && program[0].op == "touch" && len(program[0].numbers) == 2 && m.basis != nil && validViewport(view) {
		m.diagnostics = slices.DeleteFunc(m.diagnostics, func(d VendorDiagnostic) bool {
			return d.Code == "unverified_size" || d.Code == "unverified_aspect_ratio"
		})
		if len(m.diagnostics) == 0 {
			xy := program[0].numbers
			m.sourcePoint = &[2]int{xy[0] * view.Width / m.basis.Width, xy[1] * view.Height / m.basis.Height}
		}
		return
	}
	if len(program) != 3 {
		return
	}
	first, middle, last := program[0], program[1], program[2]
	if len(m.diagnostics) == 0 && first.op == "key-down" && middle.op == "onup" && last.op == "key-up" &&
		first.key != "MouseLeft" && first.key == last.key {
		m.aliasKey = first.key
	}
	if len(size) == 2 && first.op == "touch" && len(first.numbers) == 2 && middle.op == "wait" && len(middle.numbers) == 1 &&
		last.op == "touch" && len(last.numbers) == 2 {
		m.twoTap = &ldTwoTap{width: size[0], height: size[1], start: [2]int(first.numbers), end: [2]int(last.numbers), wait: middle.numbers[0]}
	}
}
