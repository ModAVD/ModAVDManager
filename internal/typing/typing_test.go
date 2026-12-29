package typing

import (
	"slices"
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	for name, tc := range map[string]struct {
		ops []Op
		ok  bool
	}{
		"text":              {[]Op{{Text: "你好 😀\n\t"}}, true},
		"text and keys":     {[]Op{{Key: "backspace", Times: 3}, {Text: "a"}, {Key: "enter"}}, true},
		"most":              {[]Op{{Text: strings.Repeat("字", maxText)}, {Key: "left", Times: maxTimes}}, true},
		"a correction":      {[]Op{{Back: 3}, {Text: "the "}}, true},
		"back and text":     {[]Op{{Back: 3, Text: "a"}}, false},
		"forward":           {[]Op{{Back: -1}}, false},
		"too far back":      {[]Op{{Back: maxText + 1}}, false},
		"nothing":           {nil, false},
		"an empty step":     {[]Op{{}}, false},
		"both":              {[]Op{{Text: "a", Key: "enter"}}, false},
		"text, twice":       {[]Op{{Text: "a", Times: 2}}, false},
		"an unknown key":    {[]Op{{Key: "power"}}, false},
		"a key code":        {[]Op{{Key: "26"}}, false},
		"too often":         {[]Op{{Key: "enter", Times: maxTimes + 1}}, false},
		"less than never":   {[]Op{{Key: "enter", Times: -1}}, false},
		"a control char":    {[]Op{{Text: "a\x1b"}}, false},
		"not UTF-8":         {[]Op{{Text: "\xff"}}, false},
		"too long together": {[]Op{{Text: strings.Repeat("a", maxText)}, {Text: "a"}}, false},
		"too many":          {slices.Repeat([]Op{{Text: "a"}}, maxOps+1), false},
	} {
		if err := Check(tc.ops); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
