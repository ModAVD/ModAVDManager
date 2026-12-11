package keymap

import (
	"strconv"
	"strings"
)

// down includes the optional size/ondown declarations. The first valid onup
// starts up and is retained even when its body is empty.
type ldProgram struct {
	down, up    []ldInstruction
	diagnostics []VendorDiagnostic
}

type ldInstruction struct {
	op         string
	line       int
	key        string
	slot       int
	from, to   *[2]int
	durationMS *int
	size       *Viewport
	malformed  bool
}

// Keep the original spelling in the IR, but a malformed phase marker or
// button directive has no effect on how subsequent instructions are read.
func (ins ldInstruction) effectiveOp() string {
	if ins.malformed {
		switch ins.op {
		case "onup", "ondown", "release", "type=lbutton":
			return ""
		}
	}
	return ins.op
}

func (p *ldProgram) report(line int, code string) {
	p.diagnostics = append(p.diagnostics, VendorDiagnostic{Line: line, Code: code})
}

// A KMP can use bare CR, LF or CRLF. Keep source line numbers across blank lines.
func parseLDMacro(source string) ldProgram {
	var p ldProgram
	var actions int
	var seenSize bool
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
		ins.malformed = issue == "invalid_arguments"
		op := ins.effectiveOp()
		if op != "size" && op != "ondown" && op != "onup" {
			actions++
		}
		// Bound malformed directives as well as executable instructions.
		count := len(p.down) + len(p.up)
		if actions > maxSequenceSteps || count >= maxSequenceSteps+3 {
			p.report(line, "too_many_instructions")
			break
		}
		if issue != "" {
			p.report(line, issue)
		}
		switch op {
		case "size":
			if seenSize {
				p.report(line, "duplicate_size")
			} else if count != 0 {
				p.report(line, "misplaced_size")
			}
			if ins.size != nil && !validViewport(*ins.size) {
				p.report(line, "invalid_size")
			}
			seenSize = true
		case "ondown":
			if count != 0 && !(count == 1 && len(p.down) == 1 && p.down[0].op == "size") {
				p.report(line, "misplaced_ondown")
			}
		case "onup":
			if len(p.up) > 0 {
				p.report(line, "duplicate_onup")
			}
		}
		if op == "onup" || len(p.up) > 0 {
			p.up = append(p.up, ins)
		} else {
			p.down = append(p.down, ins)
		}
	}
	return p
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
			return ins, "invalid_arguments"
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
		n, err := strconv.ParseUint(slot, 10, 31)
		if err != nil || n == 0 || len(args) != 2 {
			return ins, "invalid_arguments"
		}
		ins.slot = int(n)
		ins.op = "press-N"
	}
	var values [5]int
	for i, arg := range args {
		n, err := strconv.ParseUint(arg, 10, 31)
		if err != nil {
			return ins, "invalid_arguments"
		}
		values[i] = int(n)
	}
	switch ins.op {
	case "size":
		ins.size = &Viewport{Width: values[0], Height: values[1]}
	case "wait":
		ins.durationMS = &values[0]
	default:
		ins.from = &[2]int{values[0], values[1]}
		if len(args) >= 4 {
			ins.to = &[2]int{values[2], values[3]}
		}
		if len(args)%2 != 0 {
			ins.durationMS = &values[len(args)-1]
		}
	}
	if ins.durationMS != nil && !duration(*ins.durationMS) {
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
