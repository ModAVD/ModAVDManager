package keymap

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"unicode/utf8"

	"modavd/internal/errs"
)

func invalid(field, problem string) error {
	return errs.WithDetail(errs.Newf(errs.InvalidArgument, "按键映射字段 %s：%s", field, problem), "field", field)
}

func decode(r io.Reader, v any) error {
	data, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return errs.Wrap(errs.InvalidArgument, err, "无法读取按键映射文件").WithOutput(err.Error())
	}
	if len(data) > MaxBytes {
		return errs.New(errs.InvalidArgument, "按键映射文件超过 8 MiB")
	}
	return decodeJSON(data, v, false)
}

// Only capability reports permit additional top-level fields. Documents and
// exchange files must round-trip without dropping any fields.
func decodeJSON(data []byte, v any, allowExtensions bool) error {
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	if !utf8.Valid(data) {
		return errs.New(errs.InvalidArgument, "按键映射文件必须是 UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := readValue(d, "$", 0, jsonMembers(reflect.TypeOf(v)), allowExtensions); err != nil {
		return errs.Wrap(errs.InvalidArgument, err, "按键映射文件格式有误，无法读取").WithOutput(err.Error())
	}
	if _, err := d.Token(); err != io.EOF {
		return errs.New(errs.InvalidArgument, "按键映射文件只能包含一个 JSON 对象")
	}
	d = json.NewDecoder(bytes.NewReader(data))
	if !allowExtensions {
		d.DisallowUnknownFields()
	}
	if err := d.Decode(v); err != nil {
		return errs.Wrap(errs.InvalidArgument, err, "按键映射文件格式有误，无法读取").WithOutput(err.Error())
	}
	return nil
}

type members map[string]members

var membersByType sync.Map

// encoding/json also accepts case-insensitive matches for struct tags. Use the
// exact tags, including those of the embedded Document in the save request.
// Maps and raw JSON (including vendor formats) retain their own keys.
func jsonMembers(t reflect.Type) members {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	if cached, ok := membersByType.Load(t); ok {
		return cached.(members)
	}
	fields := members{}
	for _, f := range reflect.VisibleFields(t) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name != "" && name != "-" {
			fields[name] = jsonMembers(f.Type)
		}
	}
	membersByType.Store(t, fields)
	return fields
}

func readValue(d *json.Decoder, field string, depth int, fields members, allowExtensions bool) error {
	if depth > 16 {
		return fmt.Errorf("%s: maximum depth exceeded", field)
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			keyToken, err := d.Token()
			if err != nil {
				return err
			}
			key := keyToken.(string)
			name := strings.ToLower(key)
			if seen[name] {
				return fmt.Errorf("%s.%s: duplicate key", field, key)
			}
			seen[name] = true
			child, ok := fields[key]
			if fields != nil && !ok {
				if !allowExtensions {
					return fmt.Errorf("%s.%s: unknown field", field, key)
				}
				// encoding/json would otherwise bind a case variant to a known field.
				for known := range fields {
					if strings.EqualFold(key, known) {
						return fmt.Errorf("%s.%s: invalid field name", field, key)
					}
				}
				var ignored json.RawMessage
				if err := d.Decode(&ignored); err != nil {
					return err
				}
				continue
			}
			if err := readValue(d, field+"."+key, depth+1, child, false); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for i := 0; d.More(); i++ {
			if err := readValue(d, fmt.Sprintf("%s[%d]", field, i), depth+1, fields, false); err != nil {
				return err
			}
		}
	case nil:
		return fmt.Errorf("%s: null is not allowed", field)
	default:
		return nil
	}
	_, err = d.Token()
	return err
}
