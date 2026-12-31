// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

import (
	"bytes"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"modavd/internal/errs"
)

// mumuInt reads a number the control program writes either as a JSON number or as a string.
type mumuInt int

func (n *mumuInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*n = 0
		return nil
	}
	v, err := strconv.Atoi(s)
	*n = mumuInt(v)
	return err
}

type mumuRow struct {
	Index     *mumuInt `json:"index"`
	Name      *string  `json:"name"`
	Running   *bool    `json:"is_process_started"`
	PID       mumuInt  `json:"pid"`
	Headless  mumuInt  `json:"headless_pid"`
	Android   bool     `json:"is_android_started"`
	State     string   `json:"player_state"`
	LaunchErr mumuInt  `json:"launch_err_code"`
	Port      mumuInt  `json:"adb_port"`
	Error     mumuInt  `json:"error_code"`
}

func (r mumuRow) player() (Player, bool) {
	if r.Index == nil || r.Name == nil || *r.Index < 0 {
		return Player{}, false
	}
	var enginePID uint32
	// MuMu 12 reports the device process as pid. Other releases also
	// expose the headless engine. Prefer the device across startup phases.
	pid := r.PID
	if pid <= 0 {
		pid = r.Headless
	}
	if pid > 0 && uint64(pid) <= 1<<32-1 {
		enginePID = uint32(pid)
	}
	// Without administrator rights is_android_started stays false for a running instance.
	running := r.Running != nil && *r.Running
	ready := r.Android || (running && r.State == "start_finished" && r.LaunchErr == 0)
	return Player{
		Source: Source{Kind: "mumu", Index: int(*r.Index)}, Name: *r.Name,
		Ready: ready, Running: running, Port: int(r.Port), Error: int(r.Error),
		unknownState: r.Running == nil, enginePID: enginePID,
		launchFailed: r.LaunchErr != 0 || r.State == "start_failed" || r.State == "stopped" || r.State == "stop_finished",
	}, true
}

func mumuRowOf(raw json.RawMessage) (Player, bool) {
	var r mumuRow
	if json.Unmarshal(raw, &r) != nil {
		return Player{}, false
	}
	return r.player()
}

// parseMuMuPlayers reads the output of `info -v all`. Besides the usual object keyed by instance number the
// output can hold a single instance object, and tracking records or log lines around it. Every top-level JSON
// value in the output is looked at, and only the instance rows (those with an index and a name, in the keyed object
// under their own number) are used.
func parseMuMuPlayers(out []byte) ([]Player, error) {
	var found []Player
	values, content := 0, false
	for pos := 0; ; {
		n := bytes.IndexByte(out[pos:], '{')
		if n < 0 {
			break
		}
		pos += n
		dec := json.NewDecoder(bytes.NewReader(out[pos:]))
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			pos++
			continue
		}
		pos += int(dec.InputOffset())
		values++
		if p, ok := mumuRowOf(raw); ok {
			found = append(found, p)
			continue
		}
		var keyed map[string]json.RawMessage
		if json.Unmarshal(raw, &keyed) != nil {
			continue
		}
		content = content || len(keyed) > 0
		// MuMu keys each instance by its own number. An object with an index and a name under any other key (one
		// inside a tracking record) is not an instance.
		for k, v := range keyed {
			if p, ok := mumuRowOf(v); ok && k == strconv.Itoa(p.Index) {
				found = append(found, p)
			}
		}
	}
	if values == 0 {
		return nil, errs.New(errs.Internal, "无法识别 MuMu 模拟器返回的实例列表").WithOutput("info: bytes=" + strconv.Itoa(len(out)) + ", objects=" + strconv.Itoa(values))
	}
	// An empty object is a MuMu without instances. Objects with content but no instance in them (only tracking
	// records, an error reply) are output this code does not understand, which must not read as "no instances".
	if len(found) == 0 && content {
		return nil, errs.New(errs.Internal, "MuMu 模拟器的回复中没有实例信息").WithOutput("info: bytes=" + strconv.Itoa(len(out)) + ", objects=" + strconv.Itoa(values))
	}
	sort.SliceStable(found, func(a, b int) bool { return found[a].Index < found[b].Index })
	result := make([]Player, 0, len(found))
	for _, p := range found {
		if len(result) == 0 || result[len(result)-1].Index != p.Index {
			result = append(result, p)
		}
	}
	return result, nil
}
