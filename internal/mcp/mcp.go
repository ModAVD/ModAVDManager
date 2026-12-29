// Package mcp is the Model Context Protocol server of modavd (`modavd mcp`): JSON-RPC 2.0 over stdio, one tool per
// basic operation of emu.Manager; tools/list has those that the host supports.
//
// Hand-rolled on the standard library: stdio + tools is about ten methods, and the official Go SDK would pull HTTP /
// OAuth modules into the build. Both protocol eras are served by the same process. A request whose
// params._meta carries io.modelcontextprotocol/protocolVersion is handled statelessly as 2026-07-28 (server/discover,
// resultType, ttlMs / cacheScope, serverInfo in the result _meta); initialize negotiates 2025-11-25 / 2025-06-18 for
// the requests without it. Framing: one JSON message per line; out carries protocol messages only, diagnostics go to
// Options.Log (stderr). The logging capability is not offered (deprecated in 2026-07-28).
//
// Each tools/call (and subscriptions/listen) runs in its own goroutine with its own context, so the read loop keeps
// taking cancellations and other requests while an instance boots. The other methods are instant and answered in
// the read loop, which also keeps initialize ordered before the requests after it. notifications/cancelled cancels
// that context and suppresses everything still to be sent for the request. Instances are never stopped by the server:
// cancelling start_instance only stops waiting (killing qemu would lose guest data).
//
// Shutdown, at EOF on in, when ctx ends or when an update of the root asks the server to exit (Options.Exit): nothing
// more is written, and every call is canceled (start / stop just stop
// waiting) except the tools that write files without stopping half way (create / update / delete_instance,
// install_apk, compact_disk, set_app_proxy). The process exits right after Serve returns, so those get up to
// shutdownWait (30 s) to finish first:
// an avd.Delete cut in the middle leaves an instance directory without config.ini that modavd no longer lists nor
// deletes, an update cut between config.ini and mas-avd.json leaves the two out of step. Within the same bound Serve
// waits for the canceled calls to return and for their managers' background work (backend.Wait, at most hookWait each
// after the result). What is still running after that is canceled, given shutdownGrace, and then cut by the exit. A
// client that kills the server instead of closing stdin (or kills its whole process tree) gets no such guarantee.
package mcp

import (
	"context"
	"fmt"
	"io"
	"time"

	"modavd/internal/buildinfo"
	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/mcp/stdio"
	"modavd/internal/root"
)

type Options struct {
	// NewManager builds the manager for one tool call. log carries that call's progress messages; the server writes
	// them to Log (they are not sent to the client). Called per call, so a root fixed later (or changed files) is
	// picked up.
	NewManager func(log *logx.Logger) (*emu.Manager, error)
	// Version is serverInfo.version; "" means buildinfo.Version.
	Version string
	// Log is the server's own diagnostics (stderr). Never stdout: stdout carries the protocol only.
	Log *logx.Logger
	// Exit, when closed, ends the server the way EOF on in does (Serve returns nil): an update of the root is about to
	// replace this program, and the client's next call starts the new one (update.WatchMCPExit). nil: never.
	Exit <-chan struct{}
}

// instructions is handed to the model by the client (initialize / server/discover).
func instructions(caps toolCaps) string {
	s := fmt.Sprintf("Manages the ModAVD (patched Android Emulator) instances of one root directory, which "+
		"is fixed by the server's --root; instances are numbered 0-%d except %d. Always shut instances down with "+
		"stop_instance, which syncs the guest disk first: never kill emulator or qemu processes, that loses recently "+
		"written game data. start_instance can take minutes and reports progress; delete_instance permanently removes "+
		"an instance with all its game data. disk_info shows how big an instance's data disk is", root.MaxIndex, root.ReservedIndex)
	if caps.next.Disk.Trim {
		s += "; trim_disk requests reclamation in a running instance without waiting for guest completion"
	}
	if caps.next.Disk.Compact {
		s += "; compact_disk shrinks the file of a stopped one"
	}
	return s + "."
}

// progressEvery throttles progress notifications that do not complete a step.
const progressEvery = time.Second

// Bound shutdown and the wait for per-call background work.
const (
	shutdownWait = stdio.ShutdownWait
	hookWait     = 10 * time.Second
)

// Serve reads requests from in and writes responses / notifications to out until in reaches EOF or Options.Exit is
// closed (returns nil) or ctx ends (errs.Canceled). Either way it returns only after the file-writing calls in flight have finished, at most
// about shutdownWait later (see the package comment).
func Serve(ctx context.Context, in io.Reader, out io.Writer, opt Options) error {
	if opt.NewManager == nil {
		return errs.New(errs.Internal, "MCP 服务没有设置实例管理器（NewManager）")
	}
	newBackend := func(log *logx.Logger) (backend, error) {
		m, err := opt.NewManager(log)
		if err != nil {
			return nil, err
		}
		if m == nil {
			return nil, errs.New(errs.Internal, "实例管理器为空")
		}
		return m, nil
	}
	return newServer(opt, newBackend).serve(ctx, in, out)
}

type server struct {
	newBackend                            func(*logx.Logger) (backend, error)
	log                                   *logx.Logger
	version                               string
	caps                                  toolCaps
	exit                                  <-chan struct{}
	progressEvery, shutdownWait, hookWait time.Duration
}

func newServer(opt Options, newBackend func(*logx.Logger) (backend, error)) *server {
	if opt.Log == nil {
		opt.Log = logx.Nop()
	}
	if opt.Version == "" {
		opt.Version = buildinfo.Version
	}
	return &server{newBackend: newBackend, log: opt.Log, exit: opt.Exit, version: opt.Version, caps: hostToolCaps(),
		progressEvery: progressEvery, shutdownWait: shutdownWait, hookWait: hookWait}
}

func (s *server) serve(ctx context.Context, in io.Reader, out io.Writer) error {
	var defs []*stdio.Tool
	for _, t := range toolDefs(s.caps) {
		t.Invoke = func(c stdio.Call, a stdio.Arguments) (stdio.ToolResult, func()) { return s.invoke(c, t, a) }
		defs = append(defs, t.Tool)
	}
	wire, err := stdio.New(stdio.Options{Name: "modavd", Title: "ModAVD", Version: s.version, Log: s.log,
		Exit: s.exit, ExitMessage: "ModAVD 正在更新，MCP 服务退出；客户端重新连接后用的就是新版",
		Instructions: instructions(s.caps), ShutdownWait: s.shutdownWait}, defs)
	if err != nil {
		return err
	}
	return wire.Serve(ctx, in, out)
}
