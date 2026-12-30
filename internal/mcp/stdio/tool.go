package stdio

import (
	"encoding/json"
	"maps"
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

	// Unlisted keeps the tool out of tools/list. A call by name still runs it, so its own refusal is the answer.
	Unlisted bool `json:"-"`
	// unlisted are the arguments that HideInput took out of InputSchema.
	unlisted map[string]bool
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
	if required {
		keys, _ := t.InputSchema["required"].([]string)
		t.InputSchema["required"] = append(keys, name)
	}
}

// HideInput takes an optional argument out of the schema, but CheckArgs still lets it through: older callers may send
// its default value, and any other value gets the refusal of the operation itself.
func (t *Tool) HideInput(name string) {
	delete(t.InputSchema["properties"].(map[string]any), name)
	if t.unlisted == nil {
		t.unlisted = map[string]bool{}
	}
	t.unlisted[name] = true
}

// CheckArgs checks the object schema produced by NewTool, AddInput and HideInput.
// The caller maps usage errors to its own tool result before invoking the backend.
func (t *Tool) CheckArgs(a Arguments) error {
	props, _ := t.InputSchema["properties"].(map[string]any)
	var unknown []string
	for k := range a {
		if _, ok := props[k]; !ok && !t.unlisted[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		if len(props) == 0 {
			return errs.Newf(errs.Usage, "%s 不接受参数，收到了: %s", t.Name, strings.Join(unknown, ", "))
		}
		return errs.Newf(errs.Usage, "不认识的参数: %s（%s 只接受 %s）", strings.Join(unknown, ", "), t.Name,
			strings.Join(slices.Sorted(maps.Keys(props)), ", "))
	}
	required, ok := t.InputSchema["required"].([]string)
	if !ok && t.InputSchema["required"] != nil {
		return errs.New(errs.Internal, "invalid MCP required property list")
	}
	for _, k := range required {
		if v, ok := a[k]; !ok || IsNull(v) {
			return errs.Newf(errs.Usage, "缺少参数 %s", k)
		}
	}
	return nil
}
