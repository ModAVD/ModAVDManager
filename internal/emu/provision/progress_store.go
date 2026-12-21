package provision

import (
	"encoding/json"
	"errors"
	"io/fs"
	"modavd/internal/emu/contract"
	"modavd/internal/logx"
	"modavd/internal/root"
	"os"
	"path/filepath"
	"strconv"
)

// ProgressStore publishes the owning create process's progress for status readers.
type ProgressStore struct {
	Root        *root.Root
	Log         *logx.Logger
	WriteAtomic func(string, []byte, string) error
}

// createProgressFile is the content of Path.
type createProgressFile struct {
	ETA     contract.CreateETA `json:"create_eta,omitzero"`
	Percent int                `json:"percent"`
	Step    string             `json:"step"`
	Message string             `json:"message"`
}

// Path is <root>\avd\.mas_<i>.create.progress: where the setup under way keeps its progress, for status
// / list in other processes. Written by the process holding the create lock only, removed when the setup ends.
func (m ProgressStore) Path(i int) string {
	return filepath.Join(m.Root.AvdHome(), "."+root.AvdName(i)+".create.progress")
}

// Write replaces the progress file (temp file + rename, so a reader never sees half of it). A failure
// only costs other processes the percentage.
func (m ProgressStore) Write(i int, ev contract.Progress) {
	b, err := json.Marshal(createProgressFile{ETA: ev.CreateETA, Percent: ev.Percent(), Step: ev.Step, Message: ev.Message})
	if err == nil {
		err = m.WriteAtomic(m.Path(i), b, strconv.Itoa(os.Getpid()))
	}
	if err != nil {
		m.Log.Debugf("实例 %d 记不下新建进度: %v", i, err)
	}
}

func (m ProgressStore) Remove(i int) {
	if err := os.Remove(m.Path(i)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		m.Log.Debugf("实例 %d 删不掉新建进度文件: %v", i, err)
	}
}

// Read is the percentage the setup under way last wrote (0 when there is none or it cannot be read).
func (m ProgressStore) Read(i int) (int, contract.CreateETA) {
	var f createProgressFile
	b, err := os.ReadFile(m.Path(i))
	if err != nil || json.Unmarshal(b, &f) != nil {
		return 0, contract.CreateETA{}
	}
	return max(0, min(f.Percent, 100)), f.ETA
}
