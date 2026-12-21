// Package bootprogress owns the persisted progress and recent timing samples of one boot.
package boot

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/root"
)

// The boot wait moves along this section of the overall start progress.
const (
	WaitFrom        = 100
	WaitTo          = 600
	defaultEstimate = 30 * time.Second
)

func WaitDone(elapsed, expect time.Duration) int {
	if expect <= 0 {
		expect = defaultEstimate
	}
	return WaitFrom + contract.EstimatedDone(elapsed, expect, WaitTo-WaitFrom)
}

func estimateOf(seconds []float64) time.Duration {
	return contract.MedianEstimate(seconds, defaultEstimate)
}

// ProgressStore addresses the per-instance files in an AVD directory. The caller owns
// the start lock and decides whether a persisted progress sample is still live.
type ProgressStore struct {
	AvdHome string
}

type history struct {
	Seconds []float64 `json:"seconds"`
}

func (s ProgressStore) HistoryPath(i int) string {
	return filepath.Join(s.AvdHome, "."+root.AvdName(i)+".boot-times.json")
}

func (s ProgressStore) readHistory(i int) history {
	var h history
	if b, err := os.ReadFile(s.HistoryPath(i)); err == nil {
		_ = json.Unmarshal(b, &h)
	}
	return h
}

func (s ProgressStore) Estimate(i int) time.Duration {
	return estimateOf(s.readHistory(i).Seconds)
}

// RecordSeconds records a completed launch's time to sys.boot_completed.
func (s ProgressStore) RecordSeconds(i int, seconds float64) error {
	if !(seconds > 0) || math.IsInf(seconds, 0) {
		return nil
	}
	h := s.readHistory(i)
	h.Seconds = append(h.Seconds, math.Round(seconds*10)/10)
	if n := len(h.Seconds); n > contract.BootHistoryMax {
		h.Seconds = h.Seconds[n-contract.BootHistoryMax:]
	}
	return writeJSON(s.HistoryPath(i), "boot-times", h)
}

type progressFile struct {
	Round string `json:"round"`
	Step  string `json:"step"`
	Done  int    `json:"done"`
}

func (s ProgressStore) ProgressPath(i int) string {
	return filepath.Join(s.AvdHome, "."+root.AvdName(i)+".boot-progress.json")
}

func (s ProgressStore) Publish(i int, round, step string, done int) error {
	return writeJSON(s.ProgressPath(i), round, progressFile{Round: round, Step: step, Done: done})
}

func (s ProgressStore) Read(i int) (contract.BootProgressSnapshot, bool) {
	var p progressFile
	b, err := os.ReadFile(s.ProgressPath(i))
	if err != nil || json.Unmarshal(b, &p) != nil || p.Round == "" || p.Done <= 0 {
		return contract.BootProgressSnapshot{}, false
	}
	return contract.BootProgressSnapshot(p), true
}

func (s ProgressStore) Clear(i int) error {
	err := os.Remove(s.ProgressPath(i))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// Readers may have the target open on Windows. Keep the retry and cleanup
// semantics used by the manager's original file replacement helper.
func writeJSON(path, tag string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + "." + tag + ".tmp"
	err = os.WriteFile(tmp, b, 0o644)
	if err == nil {
		err = root.ReplaceWithRetry(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
