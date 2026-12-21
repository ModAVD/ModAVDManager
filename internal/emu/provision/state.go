package provision

import (
	"context"
	"fmt"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

const (
	Creating    = "creating"
	Failed      = "failed"
	Interrupted = "新建它的程序中途退出了"
)

// Attempt owns creation metadata and cancellation. Its locks are the same
// cross-process locks used by the public stop and create entry points.
type Attempt struct {
	Root      *root.Root
	Held      func(int) bool
	LockStop  func(context.Context, int) (*host.FileLock, error)
	TryCreate func(int) (*host.FileLock, error)
}

// State is the creation state of instance i: "" (ready, or made before 0.2.0), "creating" or "failed", with the
// failure's message and log. A "creating" nobody works on (its lock is free) is a create that was killed: failed.
func (m Attempt) State(i int) (state, message, logFile string) {
	meta := m.Root.InstanceMeta(i)
	if meta == nil {
		return "", "", ""
	}
	state, _ = meta.Get("creationState").Str()
	message, _ = meta.Get("creationError").Str()
	logFile, _ = meta.Get("creationLog").Str()
	switch state {
	case Creating:
		if !m.Held(i) {
			return Failed, Interrupted, logFile
		}
		return state, "", ""
	case Failed:
		return state, message, logFile
	}
	return "", "", ""
}

// Recorded is instances.<i>.creationState as written, without asking who holds the lock.
func (m Attempt) Recorded(i int) string {
	if meta := m.Root.InstanceMeta(i); meta != nil {
		s, _ := meta.Get("creationState").Str()
		return s
	}
	return ""
}

// IsCreating: this boot belongs to a create that is setting the instance up. Create shuts the instance down
// when its setup is done, so after-boot work that only pays off while it keeps running is left out.
func (m Attempt) IsCreating(i int) bool {
	return m.Root != nil && m.Recorded(i) == Creating
}

func (m Attempt) Set(i int, state, message, logFile string) error {
	return m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		for _, k := range []string{"creationState", "creationError", "creationLog"} {
			meta.Delete(k)
		}
		if state == "" {
			return nil
		}
		meta.Set("creationState", jsonord.NewString(state))
		if message != "" {
			meta.Set("creationError", jsonord.NewString(message))
		}
		if logFile != "" {
			meta.Set("creationLog", jsonord.NewString(logFile))
		}
		return nil
	})
}

// RequireReady is the error of an operation on an instance whose setup is running or failed ("" state: nil).
func (m Attempt) RequireReady(i int, what string) error {
	state, message, logFile := m.State(i)
	switch state {
	case Creating:
		return errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 正在新建（后台开机做初始化），%s", i, what).
			WithAdvice("等它做完；进度用 modavd status 查看"), map[string]string{errs.Reason: "locked", errs.Lock: "create"})
	case Failed:
		advice := fmt.Sprintf("用 modavd create --resume %d 重新初始化，或者 modavd delete %d --yes 删掉", i, i)
		if logFile != "" {
			advice += "；日志见 " + logFile
		}
		if message == "" {
			message = "初始化没做完"
		}
		// the reason last: a setup error has its own brackets
		return errs.Newf(errs.NotReady, "ModAVD 实例 %d 新建时初始化失败，%s：%s", i, what, message).WithAdvice(advice)
	}
	return nil
}
