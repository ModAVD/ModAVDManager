// Package typing is what a page sends while somebody types into an instance: finished text and a few keys, in order.
package typing

import (
	"errors"
	"unicode/utf8"
)

const (
	maxOps   = 64
	maxText  = 2000 // characters in all
	maxTimes = 200  // presses of one key in one Op
)

// Op is one step: text to put in, Back units (UTF-16) to take away before the cursor, or a key by its name (KeyCode),
// pressed Times times (0 is once).
type Op struct {
	Text  string `json:"text,omitempty"`
	Back  int    `json:"back,omitempty"`
	Key   string `json:"key,omitempty"`
	Times int    `json:"times,omitempty"`
}

// keys are the only ones there are: a page cannot send any key code it likes.
var keys = map[string]uint32{
	"backspace": 67, "delete": 112, "enter": 66, "left": 21, "right": 22, "up": 19, "down": 20, "line_start": 122, "line_end": 123,
}

// KeyCode is the Android key code of a key's name.
func KeyCode(name string) (code uint32, ok bool) {
	code, ok = keys[name]
	return code, ok
}

// Check refuses what no page of ours sends. The error does not contain the text.
func Check(ops []Op) error {
	if len(ops) == 0 || len(ops) > maxOps {
		return errors.New("bad number of steps")
	}
	characters := 0
	for _, op := range ops {
		_, key := keys[op.Key]
		switch {
		case op.Back > 0 && op.Back <= maxText && op.Text == "" && op.Key == "" && op.Times == 0:
		case op.Back != 0:
			return errors.New("bad step")
		case op.Text != "" && op.Key == "" && op.Times == 0 && clean(op.Text):
			characters += utf8.RuneCountInString(op.Text)
		case op.Text == "" && key && op.Times >= 0 && op.Times <= maxTimes:
		default:
			return errors.New("bad step")
		}
	}
	if characters > maxText {
		return errors.New("too much text")
	}
	return nil
}

// clean: valid text without control characters other than a new line and a tab.
func clean(text string) bool {
	if !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if r < ' ' && r != '\n' && r != '\t' || r == 0x7f {
			return false
		}
	}
	return true
}
