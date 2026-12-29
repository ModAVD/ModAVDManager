package instsettings

import (
	"bytes"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2/unstable"

	"modavd/internal/errs"
)

// WithNextAppRoot edits just the value. Preserve comments, unknown settings,
// the BOM and line endings, including in hand-written dotted and inline forms.
func WithNextAppRoot(data []byte, value string) ([]byte, error) {
	invalid := errs.New(errs.Internal, "无法保存实例的应用 Root 设置").WithOutput("modavd.toml: [guest].next_app_root")
	if value == AutoValue {
		value = "\"auto\""
	} else if value != "true" && value != "false" {
		return nil, invalid
	}
	return withSetting(data, KeyNextAppRoot, value, invalid)
}

// WithNextTranslator edits the choice in place; it never rewrites another option.
func WithNextTranslator(data []byte, value string) ([]byte, error) {
	invalid := errs.New(errs.Internal, "无法保存实例的转译方式").WithOutput("modavd.toml: [guest].next_translator")
	if !ValidNextTranslator(value) {
		return nil, invalid
	}
	return withSetting(data, KeyNextTranslator, strconv.Quote(value), invalid)
}

func ValidNextTranslator(value string) bool {
	return value == "auto" || value == "google" || value == "digitalis"
}

// WithNextInstaller edits the choice in place; it never rewrites another option.
func WithNextInstaller(data []byte, value string) ([]byte, error) {
	invalid := errs.New(errs.Internal, "无法保存实例的应用安装器选择").WithOutput("modavd.toml: [guest].next_installer")
	if !ValidNextInstaller(value) {
		return nil, invalid
	}
	return withSetting(data, KeyNextInstaller, strconv.Quote(value), invalid)
}

func ValidNextInstaller(value string) bool {
	return value == AutoValue || value == "installerx" || value == "stock"
}

func withSetting(data []byte, key, value string, invalid error) ([]byte, error) {
	section, name, _ := strings.Cut(key, ".")
	if vals, _ := parse(data); vals == nil {
		return nil, invalid
	}
	base := bytes.TrimPrefix(data, utf8BOM)
	nl := "\n"
	if bytes.Contains(base, []byte("\r\n")) {
		nl = "\r\n"
	}
	start, end := len(base), len(base)
	insert := nl + "[" + section + "]" + nl + name + " = " + value + nl
	var p unstable.Parser
	p.Reset(base)
	var table []string
	var visit func([]string, *unstable.Node) bool
	visit = func(parent []string, e *unstable.Node) bool {
		keys, _ := keyOf(&p, e.Key())
		path := append(slices.Clone(parent), keys...)
		v := e.Value()
		if o, ok := optionAt(path); ok && o.key == key {
			start = int(v.Raw.Offset)
			end = start + int(v.Raw.Length)
			insert = value
			return true
		}
		if len(parent) == 0 && path[0] == section {
			if len(path) > 1 {
				start, end = 0, 0
				insert = key + " = " + value + nl
			} else if v.Kind == unstable.InlineTable {
				start = int(v.Raw.Offset) + 1
				end = start
				insert = name + " = " + value
				it := v.Children()
				for it.Next() {
					if it.Node().Kind == unstable.KeyValue {
						if visit(path, it.Node()) {
							return true
						}
						insert = name + " = " + value + ", "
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
			if len(table) == 1 && table[0] == section {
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
				insert = nl + name + " = " + value
			}
		}
	}
	offset := len(data) - len(base)
	out := slices.Replace(bytes.Clone(data), offset+start, offset+end, []byte(insert)...)
	vals, _ := parse(out)
	if fv, ok := vals[key]; !ok || fv.invalid {
		return nil, invalid
	}
	return out, nil
}
