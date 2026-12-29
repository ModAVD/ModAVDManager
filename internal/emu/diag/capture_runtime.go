// Copyright 2026 Ji Mao Cai
package diag

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"

	"modavd/internal/diagnostics"
	"modavd/internal/host"
	"modavd/internal/root"
)

// bufferReceipt is valid for the first stream of one launch only. A policy
// change or a restarted server always takes the normal setup path.
type bufferReceipt struct {
	Index   int
	PID     uint32
	Created uint64
	Enabled bool
	Since   string
}

func (b *bufferReceipt) matches(i int, q host.Process, p diagnostics.State) bool {
	return b != nil && b.Index == i && q.PID != 0 && q.Created != 0 &&
		b.PID == q.PID && b.Created == q.Created && b.Enabled == p.Enabled && b.Since == p.Since
}

// CaptureRuntimeToken encodes a root's runtime config as a URL-safe token for helper processes.
func CaptureRuntimeToken(r *root.Root) (string, error) {
	return captureRuntimeToken(r, nil)
}

func captureRuntimeToken(r *root.Root, applied *bufferReceipt) (string, error) {
	c, err := r.RuntimeConfig()
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(struct {
		root.RuntimeConfig
		Buffer *bufferReceipt `json:"buffer,omitempty"`
	}{c, applied})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// CaptureRuntimeFromToken decodes and validates a runtime snapshot token against root r.
func CaptureRuntimeFromToken(r *root.Root, token string) (*root.Root, error) {
	return captureRuntimeFromToken(r, token, nil)
}

func captureRuntimeFromToken(r *root.Root, token string, applied **bufferReceipt) (*root.Root, error) {
	if len(token) > 16<<10 {
		return nil, fmt.Errorf("运行快照过长")
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	var wire struct {
		SDKRoot             *string        `json:"sdk_root"`
		PortBase            *int           `json:"port_base"`
		AdbServerPort       *int           `json:"adb_server_port"`
		ScriptAdbServerPort *int           `json:"script_adb_server_port"`
		Buffer              *bufferReceipt `json:"buffer,omitempty"`
	}
	if err := d.Decode(&wire); err != nil {
		return nil, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("运行快照尾部不是空白")
	}
	if wire.SDKRoot == nil || wire.PortBase == nil || wire.AdbServerPort == nil || wire.ScriptAdbServerPort == nil {
		return nil, fmt.Errorf("运行快照缺少字段")
	}
	snapshot, err := r.WithRuntime(root.RuntimeConfig{SDKRoot: *wire.SDKRoot, PortBase: *wire.PortBase, AdbServerPort: *wire.AdbServerPort, ScriptAdbServerPort: *wire.ScriptAdbServerPort})
	if err == nil && applied != nil {
		*applied = wire.Buffer
	}
	return snapshot, err
}
