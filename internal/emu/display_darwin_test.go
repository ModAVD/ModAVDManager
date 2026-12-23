//go:build darwin && arm64 && cgo

package emu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/macos"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

func TestW2RecoverGrant(t *testing.T) {
	// "lost" means no reply, including the case in which Commit reached
	// the listener. The trace must never contain a second Attach or Revoke.
	for _, tt := range []struct {
		name, phase    string
		fresh          bool
		replies, trace string
		want           error
	}{
		{"normal", "pending", true, "Ready Active", "Attach granted Commit active", nil},
		{"lost attach", "pending", true, "lost Ready Active", "Attach Status granted Commit active", nil},
		{"lost commit", "pending", true, "Ready lost Active", "Attach granted Commit Status active", nil},
		{"both lost", "pending", true, "lost Ready lost Active", "Attach Status granted Commit Status active", nil},
		{"commit did not arrive", "pending", true, "Ready lost Ready lost Active", "Attach granted Commit Status granted Commit Status active", nil},
		{"restart before commit", "pending", false, "Ready Active", "Status granted Commit active", nil},
		{"restart after commit", "granted", false, "Active Active", "Status Activate active", nil},
		{"already active", "active", false, "Active Active", "Status Activate active", nil},
		{"different boot", "granted", false, "stale", "Status", macos.ErrStaleSession},
		{"replaced before commit", "pending", true, "Ready stale", "Attach granted Commit", macos.ErrStaleSession},
		{"wrong signature", "pending", true, "peer", "Attach", macos.ErrDisplayPeer},
		{"unrecorded commit", "pending", true, "Active", "Attach", macos.ErrStaleSession},
		{"phase rollback", "active", false, "Ready", "Status", macos.ErrDisplayControl},
		{"closed during activate", "active", false, "Active stale", "Status Activate", macos.ErrStaleSession},
		{"preparing", "pending", true, "Preparing Ready Active", "Attach Status granted Commit active", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var trace []string
			replies := strings.Fields(tt.replies)
			grant := displayGrant{
				call: func(command string) (string, error) {
					trace = append(trace, command)
					if len(replies) == 0 {
						t.Fatalf("unexpected command %s", command)
					}
					result := replies[0]
					replies = replies[1:]
					switch result {
					case "lost":
						return "", macos.ErrDisplayControl
					case "stale":
						return "", macos.ErrStaleSession
					case "peer":
						return "", macos.ErrDisplayPeer
					}
					return result, nil
				},
				publish: func(stage string) error { trace = append(trace, stage); return nil },
			}
			err := grant.run(t.Context(), tt.fresh, tt.phase, "Activate")
			if !errors.Is(err, tt.want) || !slices.Equal(trace, strings.Fields(tt.trace)) || len(replies) != 0 {
				t.Fatalf("got %v %v", trace, err)
			}
		})
	}
}

func TestW2PreparingDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, timeout := range []time.Duration{time.Second, 5 * time.Second} {
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			attaches, polls, commits := 0, 0, 0
			g := displayGrant{
				call: func(command string) (string, error) {
					switch command {
					case "Attach":
						attaches++
					case "Status":
						polls++
						if polls == 30 {
							return "Ready", nil
						}
					case "Commit":
						commits++
						return "Active", nil
					default:
						t.Fatalf("unexpected %s", command)
					}
					return "Preparing", nil
				},
				publish: func(string) error { return nil },
			}
			err := g.run(ctx, true, "pending", "Activate")
			cancel()
			if attaches != 1 || polls == 0 {
				t.Fatalf("Attach=%d, Status=%d", attaches, polls)
			}
			if timeout == time.Second {
				if !errors.Is(err, context.DeadlineExceeded) || errs.CodeOf(windowFailure(err)) != errs.Timeout || commits != 0 {
					t.Fatalf("expired grant: %v, commits=%d", err, commits)
				}
			} else if err != nil || polls != 30 || commits != 1 {
				t.Fatalf("slow first frame: %v, polls=%d, commits=%d", err, polls, commits)
			}
		}
	})
}

func TestW2WindowFailure(t *testing.T) {
	for _, tc := range []struct {
		cause error
		code  string
	}{
		{context.DeadlineExceeded, errs.Timeout},
		{context.Canceled, errs.Canceled},
		{macos.ErrDisplayPeer, errs.LaunchFailed},
	} {
		err := windowFailure(errors.Join(errors.New("private detail"), tc.cause))
		if errs.CodeOf(err) != tc.code || strings.Contains(err.Error(), "private detail") {
			t.Fatalf("got %v, want %s without private details", err, tc.code)
		}
	}
}

func TestW2JournalBeforeCommit(t *testing.T) {
	for _, fail := range []string{"granted", "active", "cancel"} {
		t.Run(fail, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			commits := 0
			g := displayGrant{call: func(command string) (string, error) {
				switch command {
				case "Attach":
					return "Ready", nil
				case "Commit":
					commits++
					return "Active", nil
				default:
					t.Fatalf("unexpected command %s", command)
					return "", nil
				}
			}, publish: func(phase string) error {
				if phase == fail {
					return macos.ErrStaleSession
				}
				if fail == "cancel" {
					cancel()
				}
				return nil
			}}
			if err := g.run(ctx, true, "pending", "Activate"); err == nil || (commits == 1) != (fail == "active") {
				t.Fatalf("got %d commits, %v", commits, err)
			}
		})
	}
}

func TestW2MatchBootAndProcess(t *testing.T) {
	rec := windowRecord{PID: 42, Created: 13, Engine: string(engine.Next), QemuPID: 21, QemuCreated: 11,
		Protocol: 1, State: "active", BootID: "ec5a17f9-73ea-40c4-814c-6aca380d67e5", LaunchID: macos.DisplayID(), WindowSessionID: macos.DisplayID(), GrantRequestID: macos.DisplayID(), Rendezvous: macos.DisplayID()[:16]}
	lease := root.NextLease{QEMU: root.NextProcess{PID: 21, Created: 11}, LaunchID: rec.LaunchID, BootID: rec.BootID}
	if !displayMatches(rec, lease) {
		t.Fatal("valid target")
	}
	for _, change := range []func(*windowRecord){
		func(r *windowRecord) { r.BootID = "ac5a17f9-73ea-40c4-814c-6aca380d67e5" },
		func(r *windowRecord) { r.LaunchID = macos.DisplayID() },
		func(r *windowRecord) { r.QemuCreated++ },
		func(r *windowRecord) { r.QemuPID++ },
		func(r *windowRecord) { r.Protocol++ },
		func(r *windowRecord) { r.State = "unknown" },
		func(r *windowRecord) { r.WindowSessionID = "" },
		func(r *windowRecord) { r.GrantRequestID = "" },
	} {
		other := rec
		change(&other)
		if displayMatches(other, lease) {
			t.Fatal("stale record accepted")
		}
	}
}

type fakeDisplayGuest struct {
	failure string
	stream  *os.File
}

const displayTestBoot = "abcdef01-1000-4000-8000-000000000000"

func (g *fakeDisplayGuest) GuestID(context.Context) (string, error) {
	switch g.failure {
	case "guest":
		return "", os.ErrDeadlineExceeded
	case "rebooted":
		return "abcdef01-1000-4000-8000-000000000001", nil
	}
	return displayTestBoot, nil
}
func (g *fakeDisplayGuest) Heartbeat(context.Context, string) (*os.File, error) {
	if g.failure == "heartbeat" {
		return nil, os.ErrDeadlineExceeded
	}
	f, err := os.Open(os.DevNull)
	g.stream = f
	return f, err
}
func (*fakeDisplayGuest) DisplayCredential() (int, []byte, error) {
	panic("credential read before Attach")
}

func displayTestLease(t *testing.T, m *Manager) root.NextLease {
	t.Helper()
	r := m.Root
	if err := os.WriteFile(filepath.Join(r.Dir, root.MetadataFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareNextHome(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(r.AvdHome(), "mas_0.avd"), r.EngineEmulatorDir(), r.CoreDir()} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	l, err := r.NewNextLease(0)
	if err != nil {
		t.Fatal(err)
	}
	l.Phase, l.BootID = "ready", displayTestBoot
	l.Launcher, l.QEMU = root.NextProcess{PID: 111, Created: 1}, root.NextProcess{PID: 222, Created: 2}
	if err := r.WriteNextLease(l); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestW2RevokeWarning(t *testing.T) {
	t.Setenv("MODAVD_NEXT_DISPLAY", "")
	m := bootTestManager(t)
	l := displayTestLease(t, m)
	var warnings []string
	m.Log = logx.New(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warnings = append(warnings, msg)
		}
	})
	m.revokeNextDisplay(t.Context(), l)
	if len(warnings) != 0 {
		t.Fatal("unexpected warning for a headless instance")
	}
	self, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("self")
	}
	rec := windowRecord{PID: self.PID, Created: self.Created, Protocol: 1, State: "active", Engine: string(engine.Next),
		QemuPID: l.QEMU.PID, QemuCreated: l.QEMU.Created, BootID: l.BootID, LaunchID: l.LaunchID,
		GrantRequestID: macos.DisplayID(), Rendezvous: macos.DisplayID()[:16], WindowSessionID: macos.DisplayID()}
	if err := windowrec.WriteNext(m.Root, l.Instance, rec); err != nil {
		t.Fatal(err)
	}
	m.revokeNextDisplay(t.Context(), l)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "display_unavailable") {
		t.Fatal("missing warning for an unreachable holder")
	}
	for _, private := range []string{m.Root.Dir, rec.BootID, rec.LaunchID, rec.Rendezvous, rec.GrantRequestID, rec.WindowSessionID} {
		if strings.Contains(warnings[0], private) {
			t.Fatal("warning leaked session details")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	m.retireExitedDisplay(ctx, l)
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal("did not give the live display time to drain")
	}
	if got, ok := m.readNextDisplay(l.Instance); !ok || got != rec {
		t.Fatal("unconfirmed revocation removed a live holder")
	}
	rec.Created++ // The recorded process incarnation is gone.
	if err := windowrec.WriteNext(m.Root, l.Instance, rec); err != nil {
		t.Fatal(err)
	}
	other := l
	other.LaunchID = macos.DisplayID()
	m.retireExitedDisplay(t.Context(), other)
	if got, ok := m.readNextDisplay(l.Instance); !ok || got != rec {
		t.Fatal("removed a record from another boot")
	}
	lock, ok, err := m.tryOperationLock(l.Instance, "window")
	if err != nil || !ok {
		t.Fatalf("hold window lock: acquired=%v err=%v", ok, err)
	}
	defer lock.Unlock()
	synctest.Test(t, func(t *testing.T) {
		short, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
		defer cancel()
		m.retireExitedDisplay(short, l)
		if !errors.Is(short.Err(), context.DeadlineExceeded) {
			t.Fatal("gave up on the busy window lock before the deadline")
		}
		if got, ok := m.readNextDisplay(l.Instance); !ok || got != rec {
			t.Fatal("removed a record without the window lock")
		}
		time.AfterFunc(20*time.Millisecond, lock.Unlock)
		m.retireExitedDisplay(t.Context(), l)
	})
	if _, err := os.Lstat(windowrec.Path(m.Root, l.Instance)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale record after verified exit")
	}
}

func TestW2ReserveRetry(t *testing.T) {
	for _, stage := range []string{"session", "guest", "rebooted", "heartbeat", "launch", "cancel", "conflict", "write"} {
		t.Run(stage, func(t *testing.T) {
			m := bootTestManager(t)
			l := displayTestLease(t, m)
			session := &fakeDisplayGuest{failure: stage}
			calls, discarded := 0, 0
			open := func() (displayGuest, error) {
				if session.failure == "session" {
					return nil, os.ErrPermission
				}
				return session, nil
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			path := m.windowRecordPath(0)
			if stage == "write" {
				if os.Geteuid() == 0 {
					t.Skip("directory permissions cannot prevent root from writing")
				}
				// Leave the lock usable but prevent journal creation.
				if err := os.WriteFile(m.lockPath(0, "window"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				dir := filepath.Dir(path)
				if err := os.Chmod(dir, 0500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
			}
			launch := func(context.Context, string) (host.Process, func(bool), error) {
				calls++
				if session.stream == nil {
					t.Fatal("launch before heartbeat")
				}
				if m.lockHeld(0, "window") {
					t.Fatal("blocked Revoke during launch")
				}
				switch session.failure {
				case "launch":
					return host.Process{}, nil, macos.ErrDisplayBinding
				case "cancel":
					cancel()
				case "conflict":
					// Simulate a competing, unreadable holder. Never clear it.
					if err := os.Mkdir(path, 0700); err != nil {
						t.Fatal(err)
					}
				}
				process, ok := host.FindProcess(uint32(os.Getpid()))
				if !ok {
					t.Fatal("self")
				}
				return process, func(abandon bool) {
					if abandon {
						discarded++
					}
				}, nil
			}
			_, err := m.reserveDisplay(ctx, l, open, launch)
			if err == nil {
				t.Fatal("injected failure ignored")
			}
			if stage == "write" {
				if !errors.Is(err, os.ErrPermission) || os.Chmod(filepath.Dir(path), 0700) != nil {
					t.Fatal("unexpected write result", err)
				}
			}
			if stage == "conflict" {
				if err := os.Remove(path); err != nil {
					t.Fatal("removed competing holder", err)
				}
			}
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatal("left pending record")
			}
			if session.stream != nil {
				if _, err := session.stream.Stat(); !errors.Is(err, os.ErrClosed) {
					t.Fatal("open heartbeat")
				}
			}
			switch stage {
			case "cancel", "write", "conflict":
				if calls != 1 || discarded != 1 {
					t.Fatal("did not abandon own launch")
				}
			case "launch":
				if calls != 1 || discarded != 0 {
					t.Fatal("unexpected launch")
				}
			default:
				if calls != 0 {
					t.Fatal("failed guest check launched a window")
				}
			}
			session.failure = ""
			r, err := m.reserveDisplay(t.Context(), l, open, launch)
			if err != nil || r.offer == nil || r.rec.State != "pending" || !m.currentDisplay(l, r.rec) {
				t.Fatal("immediate retry failed", err)
			}
			existing, err := m.reserveDisplay(t.Context(), l, func() (displayGuest, error) {
				t.Fatal("reused holder requested credentials")
				return nil, nil
			}, nil)
			if err != nil || existing.rec != r.rec || existing.offer != nil {
				t.Fatal("duplicate launch", err)
			}
			// A lost Attach receipt must leave the journal recoverable. An
			// offer that never left this process must be rolled back instead.
			r.offer.Sent = stage == "heartbeat"
			before := discarded
			m.releaseDisplay(0, r)
			if _, err := session.stream.Stat(); !errors.Is(err, os.ErrClosed) {
				t.Fatal("heartbeat copy still open")
			}
			if r.offer.Sent {
				if discarded != before || !m.currentDisplay(l, r.rec) {
					t.Fatal("discarded a sent offer")
				}
			} else if _, err := os.Lstat(path); !os.IsNotExist(err) || discarded != before+1 {
				t.Fatal("did not roll back an unsent offer")
			}
		})
	}
}
