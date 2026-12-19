package stdio

import (
	"encoding/json"
	"slices"
	"strings"

	"modavd/internal/errs"
)

type Arguments = map[string]json.RawMessage

// Tool is one tool: the wire definition (exported fields, as tools/list sends it) plus how to run it.
type Tool struct {
	Name         string         `json:"name"`
	Title        string         `json:"title,omitempty"`
	Description  string         `json:"description"`
	InputSchema  map[string]any `json:"inputSchema"`
	OutputSchema map[string]any `json:"outputSchema,omitempty"`
	Annotations  *Annotations   `json:"annotations,omitempty"`
	Meta         map[string]any `json:"_meta,omitempty"`

	props    []string // accepted argument names, in schema order
	required []string
	// Keep allows file-writing tools to finish within the shutdown deadline.
	Keep bool `json:"-"`
	// Invoke returns the result and optional work to finish after sending it.
	Invoke func(Call, Arguments) (ToolResult, func()) `json:"-"`
}

// annotations are hints for the client (Claude Code runs ReadOnly calls in parallel, asks before destructive ones).
type Annotations struct {
	ReadOnlyHint    *bool `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool `json:"openWorldHint,omitempty"`
}

func ReadOnly() *Annotations {
	return &Annotations{ReadOnlyHint: ptr(true), OpenWorldHint: ptr(false)}
}

func Mutating(destructive, idempotent bool) *Annotations {
	return &Annotations{ReadOnlyHint: ptr(false), DestructiveHint: ptr(destructive), IdempotentHint: ptr(idempotent),
		OpenWorldHint: ptr(false)}
}

func ptr[T any](v T) *T { return &v }

func NewTool(name, title, desc string, ann *Annotations) *Tool {
	return &Tool{Name: name, Title: title, Description: desc, Annotations: ann, InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}}
}

func (t *Tool) AddInput(name string, required bool, schema map[string]any) {
	t.InputSchema["properties"].(map[string]any)[name] = schema
	t.props = append(t.props, name)
	if required {
		t.required = append(t.required, name)
		t.InputSchema["required"] = t.required
	}
}

// CheckArgs: unknown names (additionalProperties false) and missing required ones are usage errors.
func (t *Tool) CheckArgs(a Arguments) error {
	var unknown []string
	for k := range a {
		if !slices.Contains(t.props, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		if len(t.props) == 0 {
			return errs.Newf(errs.Usage, "%s 不接受参数，收到了: %s", t.Name, strings.Join(unknown, ", "))
		}
		return errs.Newf(errs.Usage, "不认识的参数: %s（%s 只接受 %s）", strings.Join(unknown, ", "), t.Name,
			strings.Join(t.props, ", "))
	}
	for _, k := range t.required {
		if v, ok := a[k]; !ok || IsNull(v) {
			return errs.Newf(errs.Usage, "缺少参数 %s", k)
		}
	}
	return nil
}
