// Copyright 2026 Ji Mao Cai
package root

import (
	"fmt"
	"path/filepath"

	"modavd/internal/jsonord"
)

// RuntimeConfig is the immutable target of one existing boot's adb operations. It contains no instance state,
// diagnostic policy or credentials. Empty SDKRoot preserves the root-local SDK meaning of LocalSDKRoot.
type RuntimeConfig struct {
	SDKRoot             string `json:"sdk_root"`
	PortBase            int    `json:"port_base"`
	AdbServerPort       int    `json:"adb_server_port"`
	ScriptAdbServerPort int    `json:"script_adb_server_port"`
}

// Preserve an in-process core binding when freezing the SDK and ports.
func (r *Root) withRuntimeMetadata(o *jsonord.Obj) *Root {
	frozen := *r
	frozen.runtime = o
	return &frozen
}

func (r *Root) runtimeMetadata() *jsonord.Obj {
	if r.runtime != nil {
		return r.runtime
	}
	return r.MetadataLoose().Obj()
}

// LaunchRuntime captures the effective SDK and ports together. A normal
// launch keeps the defaults that RuntimeSDK and Ports use for legacy data.
func (r *Root) LaunchRuntime() (*Root, error) {
	return r.resolveRuntime(r.runtimeMetadata())
}

// PreviewLaunchRuntime applies the same legacy defaults as LaunchRuntime,
// but must not guess an SDK from an unreadable file before a keymap write.
func (r *Root) PreviewLaunchRuntime() (*Root, error) {
	if r.runtime != nil {
		return r, nil
	}
	v, err := r.ReadMetadata()
	if err != nil {
		return nil, err
	}
	return r.resolveRuntime(v.Obj())
}

// SnapshotRuntime resolves all routing keys from one strict read. A running helper retains its already-validated
// snapshot even if the live metadata becomes unreadable. Policy and all deletion reads still use ReadMetadata.
func (r *Root) SnapshotRuntime() (*Root, error) {
	if r.runtime != nil {
		return r, nil
	}
	v, err := r.ReadMetadata()
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"adbServerPort", "scriptAdbServerPort"} {
		if v.Obj().Has(key) {
			if _, ok := metadataPort(v.Obj(), key); !ok {
				return nil, fmt.Errorf("无法确认运行目标 %s", key)
			}
		}
	}
	if sdk := v.Obj().Get("sdkRoot"); v.Obj().Has("sdkRoot") && sdk.Kind() != jsonord.Null {
		if _, ok := sdk.Str(); !ok {
			return nil, fmt.Errorf("无法确认运行 SDK 路径")
		}
	}
	return r.resolveRuntime(v.Obj())
}

// Keep only resolved routing values in the snapshot passed to callers.
func (r *Root) resolveRuntime(metadata *jsonord.Obj) (*Root, error) {
	frozen := r.withRuntimeMetadata(metadata)
	if err := frozen.CheckAdbPorts(); err != nil {
		return nil, err
	}
	return r.WithRuntime(RuntimeConfig{SDKRoot: frozen.LocalSDKRoot(), PortBase: frozen.Ports().Base,
		AdbServerPort: frozen.AdbServerPort(), ScriptAdbServerPort: frozen.ScriptAdbServerPort()})
}

// WithRuntime validates a transported snapshot with the same isolation rules as ordinary private adb use.
// It deliberately permits legacy port plans for existing instances; CheckPorts still guards new launches.
func (r *Root) WithRuntime(c RuntimeConfig) (*Root, error) {
	if c.SDKRoot != "" && r.WorkspaceID() != "" {
		return nil, fmt.Errorf("workspace_sdk_override")
	}
	if c.SDKRoot != "" && !filepath.IsAbs(c.SDKRoot) {
		return nil, fmt.Errorf("运行 SDK 路径必须是绝对路径")
	}
	o := jsonord.NewObject().Obj()
	o.Set("sdkRoot", jsonord.NewString(c.SDKRoot))
	o.Set(MetadataPortBase, jsonord.NewInt(int64(c.PortBase)))
	o.Set("adbServerPort", jsonord.NewInt(int64(c.AdbServerPort)))
	o.Set("scriptAdbServerPort", jsonord.NewInt(int64(c.ScriptAdbServerPort)))
	for _, key := range []string{"adbServerPort", "scriptAdbServerPort"} {
		if _, ok := metadataPort(o, key); !ok {
			return nil, fmt.Errorf("运行快照的 %s 不合规", key)
		}
	}
	if c.AdbServerPort == c.ScriptAdbServerPort {
		return nil, fmt.Errorf("运行快照的两个 adb server 端口不能相同")
	}
	frozen := r.withRuntimeMetadata(o)
	if err := frozen.CheckAdbPorts(); err != nil {
		return nil, err
	}
	return frozen, nil
}

func (r *Root) RuntimeConfig() (RuntimeConfig, error) {
	if r.runtime == nil {
		return RuntimeConfig{}, fmt.Errorf("尚未固定运行目标")
	}
	return RuntimeConfig{SDKRoot: r.LocalSDKRoot(), PortBase: r.Ports().Base, AdbServerPort: r.AdbServerPort(), ScriptAdbServerPort: r.ScriptAdbServerPort()}, nil
}
