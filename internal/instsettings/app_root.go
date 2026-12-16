package instsettings

import (
	"bytes"
	"fmt"
	"slices"

	"github.com/pelletier/go-toml/v2/unstable"
)

// WithNextAppRoot edits just the value. Preserve comments, unknown settings,
// the BOM and line endings, including in hand-written dotted and inline forms.
func WithNextAppRoot(data []byte, value string) ([]byte, error) {
	invalid := fmt.Errorf("无法修改 modavd.toml，请检查 [guest] 和 next_app_root 的写法")
	if value == AutoValue {
		value = "\"auto\""
	} else if value != "true" && value != "false" {
		return nil, invalid
	}
	if vals, _ := parse(data); vals == nil {
		return nil, invalid
	}
	base := bytes.TrimPrefix(data, utf8BOM)
	nl := "\n"
	if bytes.Contains(base, []byte("\r\n")) {
		nl = "\r\n"
	}
	start, end := len(base), len(base)
	insert := nl + "[guest]" + nl + "next_app_root = " + value + nl
	var p unstable.Parser
	p.Reset(base)
	var table []string
	var visit func([]string, *unstable.Node) bool
	visit = func(parent []string, e *unstable.Node) bool {
		keys, _ := keyOf(&p, e.Key())
		path := append(slices.Clone(parent), keys...)
		v := e.Value()
		if o, ok := optionAt(path); ok && o.key == KeyNextAppRoot {
			start = int(v.Raw.Offset)
			end = start + int(v.Raw.Length)
			insert = value
			return true
		}
		if len(parent) == 0 && path[0] == "guest" {
			if len(path) > 1 {
				start, end = 0, 0
				insert = KeyNextAppRoot + " = " + value + nl
			} else if v.Kind == unstable.InlineTable {
				start = int(v.Raw.Offset) + 1
				end = start
				insert = "next_app_root = " + value
				it := v.Children()
				for it.Next() {
					if it.Node().Kind == unstable.KeyValue {
						if visit(path, it.Node()) {
							return true
						}
						insert = "next_app_root = " + value + ", "
					}
				}
			}
		}
		return false
	}
	for p.NextExpression() {
		e := p.Expression()
		if e.Kind == unstable.KeyValue {
			if visit(table, e) {
				break
			}
		} else if e.Kind == unstable.Table || e.Kind == unstable.ArrayTable {
			table, _ = keyOf(&p, e.Key())
			if len(table) == 1 && table[0] == "guest" {
				it := e.Key()
				it.Next()
				off := int(it.Node().Raw.Offset)
				start = off + bytes.IndexByte(base[off:], '\n')
				if start < off {
					start = len(base)
				} else if start > 0 && base[start-1] == '\r' {
					start--
				}
				end = start
				insert = nl + "next_app_root = " + value
			}
		}
	}
	offset := len(data) - len(base)
	out := slices.Replace(bytes.Clone(data), offset+start, offset+end, []byte(insert)...)
	vals, _ := parse(out)
	if fv, ok := vals[KeyNextAppRoot]; !ok || fv.invalid {
		return nil, invalid
	}
	return out, nil
}
