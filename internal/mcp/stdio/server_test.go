package stdio

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"modavd/internal/logx"
)

func TestFramingAndNegotiation(t *testing.T) {
	var logs, out bytes.Buffer
	opt := Options{Name: "test", Version: "1.1", Log: logx.New(func(_ logx.Level, text string) { logs.WriteString(text) })}
	s, err := New(opt, nil)
	if err != nil {
		t.Fatal(err)
	}
	msg := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`
	// A BOM and CRLF around a 64 KiB message, then malformed input, then a final line without LF.
	input := "\xef\xbb\xbf" + strings.Repeat(" ", (64<<10)-len(msg)) + msg + "\r\nsecret\x00\n" +
		`{"jsonrpc":"2.0","id":2,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`
	if err := s.Serve(t.Context(), strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(out.Bytes()), []byte("\n"))
	if len(lines) != 3 || !bytes.Contains(lines[0], []byte(`"protocolVersion":"2025-06-18"`)) ||
		!bytes.Contains(lines[1], []byte(`"code":-32700`)) || !bytes.Contains(lines[2], []byte(`"name":"test"`)) {
		t.Fatal(out.String())
	}
	if strings.Contains(logs.String(), "secret") || strings.ContainsRune(logs.String(), 0) {
		t.Fatal("logged invalid input")
	}
	if err := s.Serve(t.Context(), strings.NewReader(""), io.Discard); err == nil {
		t.Fatal("reused a closed server")
	}
}

func TestToolValidationAndSchema(t *testing.T) {
	t1 := NewTool("inspect", "", "", ReadOnly())
	if _, err := New(Options{}, []*Tool{t1}); err == nil {
		t.Fatal("accepted nil Invoke")
	}
	t1.Invoke = func(Call, Arguments) (ToolResult, func()) { return ToolResult{}, nil }
	if _, err := New(Options{}, []*Tool{t1, t1}); err == nil {
		t.Fatal("accepted duplicate tools")
	}
	t1.InputSchema["properties"] = map[string]any{"q": map[string]any{"type": "string"}}
	t1.InputSchema["required"] = []string{"q"}
	if err := t1.CheckArgs(Arguments{"q": json.RawMessage(`"x"`)}); err != nil {
		t.Fatal(err)
	}
	if err := t1.CheckArgs(nil); err == nil {
		t.Fatal("missing required property")
	}
	if err := t1.CheckArgs(Arguments{"q": json.RawMessage("null")}); err == nil {
		t.Fatal("null required property")
	}
}

func TestToolProgressMetadataAndCancellation(t *testing.T) {
	meta := map[string]any{"custom": "kept", MetaServerInfo: "not the implementation"}
	stopped := make(chan struct{})
	tool := NewTool("inspect", "", "", ReadOnly())
	tool.Invoke = func(c Call, a Arguments) (ToolResult, func()) {
		c.Progress(1, -1, "step")
		if string(c.ID) == "2" {
			<-c.Context.Done()
			close(stopped)
		}
		return ToolResult{Content: []TextContent{}, Meta: meta}, nil
	}
	s, err := New(Options{Name: "test", Version: "1.1"}, []*Tool{tool})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	reader, input := io.Pipe()
	output, writer := io.Pipe()
	defer reader.Close()
	defer input.Close()
	defer output.Close()
	defer writer.Close()
	done := make(chan error, 1)
	go func() {
		err := s.Serve(ctx, reader, writer)
		writer.CloseWithError(err)
		done <- err
	}()
	write := func(msg string) {
		t.Helper()
		if _, err := io.WriteString(input, msg+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	dec := json.NewDecoder(output)
	read := func() map[string]any {
		t.Helper()
		var reply map[string]any
		if err := dec.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	invoke := func(id string) {
		t.Helper()
		write(`{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"inspect","_meta":{"progressToken":"p","io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`)
		progress := read()
		if progress["method"] != "notifications/progress" || progress["params"].(map[string]any)["total"] != nil {
			t.Fatal(progress)
		}
	}
	invoke("1")
	got := read()["result"].(map[string]any)["_meta"].(map[string]any)
	if got["custom"] != "kept" || got[MetaServerInfo].(map[string]any)["name"] != "test" || meta[MetaServerInfo] != "not the implementation" {
		t.Fatal(got, meta)
	}
	invoke("2")
	write(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`)
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	write(`{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	if r := read(); r["id"] != float64(3) {
		t.Fatal("canceled result escaped", r)
	}
	input.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		t.Fatalf("expected EOF, got %v", err)
	}
}
