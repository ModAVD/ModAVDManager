package instsettings

import (
	"bytes"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2/unstable"

	"modavd/internal/errs"
)

// KeyHostGPU is the instance GPU choice in modavd.toml. It is deliberately
// outside options: no host environment variable overrides an explicit choice.
const KeyHostGPU = "emulator.host_gpu"

// ValidHostGPU accepts auto (the default) and the stable keys produced by the
// host GPU probe. A key whose GPU has since gone away is still a valid saved
// value: the UI shows it unavailable and a start falls back to auto.
func ValidHostGPU(value string) bool {
	if value == AutoValue {
		return true
	}
	p := strings.Split(value, ":")
	if len(p) != 4 && !(len(p) == 5 && p[3] == "name") {
		return false
	}
	if p[0] != "vk" || !isLowerHex(p[1], 4) || !isLowerHex(p[2], 4) {
		return false
	}
	if len(p) == 4 {
		return isLowerHex(p[3], 32)
	}
	return isLowerHex(p[4], 0) && len(p[4])%2 == 0
}

func isLowerHex(s string, want int) bool {
	if (want != 0 && len(s) != want) || len(s) == 0 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// WithHostGPU edits [emulator].host_gpu in place. Comments, unknown settings,
// the BOM and line endings are preserved in table, dotted and inline forms.
func WithHostGPU(data []byte, value string) ([]byte, error) {
	invalid := errs.New(errs.Internal, "无法保存实例的显卡设置").WithOutput("modavd.toml: [emulator].host_gpu")
	if !ValidHostGPU(value) {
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
	quoted := strconv.Quote(value)
	name := "host_gpu"
	start, end := len(base), len(base)
	insert := nl + "[emulator]" + nl + name + " = " + quoted + nl
	var p unstable.Parser
	p.Reset(base)
	var table []string
	var visit func([]string, *unstable.Node) bool
	visit = func(parent []string, e *unstable.Node) bool {
		keys, _ := keyOf(&p, e.Key())
		path := append(slices.Clone(parent), keys...)
		v := e.Value()
		if len(path) == 2 && path[0] == "emulator" && path[1] == name {
			start = int(v.Raw.Offset)
			end = start + int(v.Raw.Length)
			insert = quoted
			return true
		}
		if len(parent) == 0 && path[0] == "emulator" {
			if len(path) > 1 {
				start, end = 0, 0
				insert = KeyHostGPU + " = " + quoted + nl
			} else if v.Kind == unstable.InlineTable {
				start = int(v.Raw.Offset) + 1
				end = start
				insert = name + " = " + quoted
				it := v.Children()
				for it.Next() {
					if it.Node().Kind == unstable.KeyValue {
						if visit(path, it.Node()) {
							return true
						}
						insert = name + " = " + quoted + ", "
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
			if len(table) == 1 && table[0] == "emulator" {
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
				insert = nl + name + " = " + quoted
			}
		}
	}
	offset := len(data) - len(base)
	out := slices.Replace(bytes.Clone(data), offset+start, offset+end, []byte(insert)...)
	vals, _ := parse(out)
	fv, ok := vals[KeyHostGPU]
	if !ok || fv.invalid || fv.value != value {
		return nil, invalid
	}
	return out, nil
}
