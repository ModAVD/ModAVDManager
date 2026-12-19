// Package stdio handles the MCP wire protocol and request lifetime.
// Tool execution is supplied by the caller. The launcher must not link
// the emulator Manager or embed Android programs to serve MCP requests.
package stdio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"modavd/internal/buildinfo"
	"modavd/internal/errs"
	"modavd/internal/logx"
)

const ShutdownWait = 30 * time.Second
const shutdownGrace = 2 * time.Second

// Call exposes only the context, correlation ID and optional progress sink
// for a single invocation.
type Call struct {
	Context  context.Context
	ID       json.RawMessage
	Progress func(value, total float64, message string) bool
}

type Options struct {
	Name, Title, Version, Instructions string
	Log                                *logx.Logger
	Exit                               <-chan struct{}
	ShutdownWait                       time.Duration
	ValidateMessage                    func([]byte) bool
}

type Server struct {
	instructions    string
	validateMessage func([]byte) bool

	log    *logx.Logger
	exit   <-chan struct{} // Options.Exit
	info   implementation
	tools  []*Tool
	byName map[string]*Tool

	shutdownWait time.Duration

	w      io.Writer
	wmu    sync.Mutex
	closed atomic.Bool // set at shutdown: nothing is written after it
	wfail  bool        // a write failed (logged once)

	base context.Context // parent of the call contexts, canceled when the shutdown begins
	// keep is the parent of the calls of tools that write files (Tool.Keep): canceled only when shutdownWait is
	// over, so those finish instead of being cut by the process exit.
	keep context.Context
	// inflight counts the tools/call goroutines until each has returned and waited for its manager's background
	// work. Added to in the read loop, which is also where the shutdown waits, so no Add races that Wait.
	inflight sync.WaitGroup

	mu     sync.Mutex
	calls  map[string]*call // in-flight tools/call and subscriptions/listen by IDKey
	legacy string           // revision negotiated by initialize, "" before
}

// call is one in-flight request. mu orders "cancelled" against every write for it: once cancelled is set, nothing
// more goes out for this id; once finished, no more progress.
type call struct {
	id     json.RawMessage
	key    string
	ctx    context.Context
	cancel context.CancelFunc
	token  json.RawMessage // progressToken; nil when the request has none
	keep   bool            // a file-writing tool: not canceled when the shutdown begins

	mu        sync.Mutex
	cancelled bool
	finished  bool
}

type request struct {
	id     json.RawMessage
	key    string
	method string
	params map[string]json.RawMessage // nil when absent
	meta   map[string]json.RawMessage // params._meta
	modern bool                       // 2026-07-28 request
}

func New(opt Options, defs []*Tool) *Server {
	if opt.ShutdownWait == 0 {
		opt.ShutdownWait = ShutdownWait
	}
	if opt.Log == nil {
		opt.Log = logx.Nop()
	}
	version := opt.Version
	if version == "" {
		version = buildinfo.Version
	}
	s := &Server{
		log: opt.Log, exit: opt.Exit, info: implementation{Name: opt.Name, Title: opt.Title, Version: version},
		tools: defs, instructions: opt.Instructions, validateMessage: opt.ValidateMessage,
		byName: map[string]*Tool{}, shutdownWait: opt.ShutdownWait, calls: map[string]*call{},
	}
	for _, t := range defs {
		s.byName[t.Name] = t
	}
	return s
}

func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	s.w = out
	// Not derived from ctx: shutdown first closes the output, then cancels, so a call that ends because of the
	// cancellation cannot slip its result out in between.
	base, cancelAll := context.WithCancel(context.Background())
	defer cancelAll()
	keep, cancelKeep := context.WithCancel(context.Background())
	defer cancelKeep()
	s.base, s.keep = base, keep

	lines := make(chan []byte)
	readErr := make(chan error, 1)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		br := bufio.NewReaderSize(in, (64<<10)+2)
		for {
			var line []byte
			var err error
			if s.validateMessage == nil {
				line, err = br.ReadBytes('\n')
			} else {
				// Bound memory even if a workspace client never sends a newline.
				line, err = br.ReadSlice('\n')
				if err == bufio.ErrBufferFull {
					for err == bufio.ErrBufferFull {
						_, err = br.ReadSlice('\n')
					}
					line = []byte{0} // One parse error. Resume at the next line.
				} else {
					line = bytes.Clone(line)
				}
			}
			if len(line) > 0 {
				select {
				case lines <- line:
				case <-stop:
					return
				}
			}
			if err != nil {
				readErr <- err
				return
			}
		}
	}()

	s.log.Infof("MCP 服务已启动（modavd %s），等待客户端请求", s.info.Version)
	for {
		select {
		case line := <-lines:
			s.handleLine(line)
		case err := <-readErr:
			if err == io.EOF {
				s.log.Infof("客户端已关闭标准输入，MCP 服务退出")
			}
			s.shutdown(cancelAll, cancelKeep)
			if err == io.EOF {
				return nil
			}
			return errs.Wrap(errs.Internal, err, "读取标准输入失败")
		case <-s.exit:
			s.log.Infof("ModAVD 正在更新，MCP 服务退出；客户端重新连接后用的就是新版")
			s.shutdown(cancelAll, cancelKeep)
			return nil
		case <-ctx.Done():
			s.log.Infof("MCP 服务被中止")
			s.shutdown(cancelAll, cancelKeep)
			return errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		}
	}
}

// shutdown: no more output; every in-flight call is canceled except the file-writing ones, which get up to
// shutdownWait to finish, as the process exits right after Serve (see the package comment). Within the same bound it
// waits for the canceled calls to return and for their managers' background work. The instances keep running.
func (s *Server) shutdown(cancelAll, cancelKeep context.CancelFunc) {
	s.closed.Store(true)
	s.mu.Lock()
	canceled, kept := 0, 0
	for _, c := range s.calls {
		if c.keep {
			kept++
		} else {
			canceled++
		}
	}
	s.calls = map[string]*call{}
	s.mu.Unlock()
	if canceled > 0 {
		s.log.Infof("取消 %d 个还没完成的请求", canceled)
	}
	if kept > 0 {
		s.log.Infof("等 %d 个正在写文件的请求做完再退出（最多 %.0f 秒）", kept, s.shutdownWait.Seconds())
	}
	cancelAll()

	done := make(chan struct{})
	go func() {
		s.inflight.Wait()
		close(done)
	}()
	t := time.NewTimer(s.shutdownWait)
	defer t.Stop()
	select {
	case <-done:
		cancelKeep()
		return
	case <-t.C:
	}
	s.log.Warnf("还有请求 %.0f 秒内没做完，取消它们后退出", s.shutdownWait.Seconds())
	cancelKeep()
	select {
	case <-done:
	case <-time.After(shutdownGrace):
	}
}

// ---- reading -----------------------------------------------------------------------------------------------------

func (s *Server) handleLine(line []byte) {
	// Windows PowerShell 5.1 pipes put a UTF-8 BOM in front of the first line.
	line = bytes.TrimSpace(bytes.TrimPrefix(line, []byte("\xEF\xBB\xBF")))
	if len(line) == 0 {
		return
	}
	if !json.Valid(line) || s.validateMessage != nil && !s.validateMessage(line) {
		s.log.Warnf("收到的消息不是合法 JSON，已回复解析错误: %s", clip(line))
		s.sendError(nil, CodeParseError, "Parse error", nil)
		return
	}
	var msg map[string]json.RawMessage
	if line[0] != '{' || json.Unmarshal(line, &msg) != nil {
		// JSON-RPC batches were removed in 2025-06-18.
		s.sendError(nil, CodeInvalidRequest, "Invalid Request: expected one JSON-RPC object per line", nil)
		return
	}
	rawID, hasID := msg["id"]
	key, idOK := "", false
	if hasID {
		key, idOK = IDKey(rawID)
	}
	var replyID json.RawMessage
	if idOK {
		replyID = rawID
	}
	rawMethod, hasMethod := msg["method"]
	if !hasMethod {
		_, isResult := msg["result"]
		_, isError := msg["error"]
		if isResult || isError {
			return // a response from the client; this server never sends requests
		}
		s.sendError(replyID, CodeInvalidRequest, "Invalid Request: method is missing", nil)
		return
	}
	var version, method string
	if json.Unmarshal(msg["jsonrpc"], &version) != nil || version != "2.0" {
		s.sendError(replyID, CodeInvalidRequest, `Invalid Request: jsonrpc must be "2.0"`, nil)
		return
	}
	if json.Unmarshal(rawMethod, &method) != nil {
		s.sendError(replyID, CodeInvalidRequest, "Invalid Request: method must be a string", nil)
		return
	}
	if !hasID {
		s.handleNotification(method, msg["params"])
		return
	}
	if !idOK {
		s.sendError(nil, CodeInvalidRequest, "Invalid Request: id must be a string or an integer", nil)
		return
	}
	s.handleRequest(&request{id: rawID, key: key, method: method}, msg["params"])
}

func (s *Server) handleNotification(method string, rawParams json.RawMessage) {
	switch method {
	case "notifications/cancelled":
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
			Reason    string          `json:"reason"`
		}
		if json.Unmarshal(rawParams, &p) != nil {
			return
		}
		// Unknown, finished or malformed ids are ignored: the result may already be on its way.
		if key, ok := IDKey(p.RequestID); ok {
			s.cancelCall(key, p.Reason)
		}
	case "notifications/initialized":
		s.log.Debugf("客户端已完成初始化")
	default:
		// other notifications (roots/list_changed ...) are of no interest
	}
}

func (s *Server) handleRequest(r *request, rawParams json.RawMessage) {
	if !IsNull(rawParams) {
		if !IsObject(rawParams) || json.Unmarshal(rawParams, &r.params) != nil {
			s.sendError(r.id, CodeInvalidParams, "Invalid params: params must be an object", nil)
			return
		}
	}
	if m, ok := r.params["_meta"]; ok && !IsNull(m) {
		if !IsObject(m) || json.Unmarshal(m, &r.meta) != nil {
			s.sendError(r.id, CodeInvalidParams, "Invalid params: _meta must be an object", nil)
			return
		}
	}
	if pv, ok := r.meta[MetaProtocolVersion]; ok {
		s.handleModern(r, pv)
		return
	}
	s.handleLegacy(r)
}

// handleModern: a 2026-07-28 request. Version first: an unknown revision may shape the rest differently.
func (s *Server) handleModern(r *request, rawVersion json.RawMessage) {
	var v string
	if json.Unmarshal(rawVersion, &v) != nil {
		s.sendError(r.id, CodeInvalidParams, "Invalid params: _meta "+MetaProtocolVersion+" must be a string", nil)
		return
	}
	if !slices.Contains(modernVersions, v) {
		s.log.Warnf("客户端请求的协议版本 %s 不支持（支持 %s）", v, strings.Join(modernVersions, ", "))
		s.sendError(r.id, CodeUnsupportedProtocolVersion, "Unsupported protocol version",
			map[string]any{"supported": modernVersions, "requested": v})
		return
	}
	if cc, ok := r.meta[MetaClientCapabilities]; !ok || !IsObject(cc) {
		s.sendError(r.id, CodeInvalidParams, "Invalid params: _meta "+MetaClientCapabilities+" is required", nil)
		return
	}
	r.modern = true
	switch r.method {
	case "server/discover":
		s.reply(r, discoverResult{
			ResultType:        resultComplete,
			SupportedVersions: modernVersions,
			Instructions:      s.instructions,
			TTLMs:             ListTTLMs,
			CacheScope:        cacheScope,
			Meta:              s.resultMeta(),
		})
	case "tools/list":
		s.toolsList(r)
	case "tools/call":
		s.toolsCall(r)
	case "subscriptions/listen":
		s.listen(r)
	default:
		// includes ping and logging/setLevel, which 2026-07-28 removed
		s.methodNotFound(r)
	}
}

func (s *Server) handleLegacy(r *request) {
	switch r.method {
	case "initialize":
		s.initialize(r)
	case "ping":
		// allowed before initialize too
		s.reply(r, struct{}{})
	case "tools/list", "tools/call":
		if s.negotiated() == "" {
			s.sendError(r.id, CodeInvalidParams, noVersionMessage, nil)
			return
		}
		if r.method == "tools/list" {
			s.toolsList(r)
		} else {
			s.toolsCall(r)
		}
	case "server/discover", "subscriptions/listen":
		s.sendError(r.id, CodeInvalidParams, noVersionMessage, nil)
	default:
		s.methodNotFound(r)
	}
}

var noVersionMessage = fmt.Sprintf("Invalid params: no protocol version: set params._meta[%q] (supported: %s) or send "+
	"initialize first (supported: %s)", MetaProtocolVersion, strings.Join(modernVersions, ", "),
	strings.Join(legacyVersions, ", "))

func (s *Server) negotiated() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.legacy
}

// initialize: a supported revision is echoed, anything else gets our newest one and the client decides (no error
// for a mismatch). Handled in the read loop, so later requests see the result.
func (s *Server) initialize(r *request) {
	var requested string
	if json.Unmarshal(r.params["protocolVersion"], &requested) != nil {
		s.sendError(r.id, CodeInvalidParams, "Invalid params: protocolVersion is required", nil)
		return
	}
	version := legacyVersions[0]
	if slices.Contains(legacyVersions, requested) {
		version = requested
	}
	var client struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	json.Unmarshal(r.params["clientInfo"], &client)
	s.mu.Lock()
	s.legacy = version
	s.mu.Unlock()
	s.log.Infof("客户端 %s %s 已连接，协议版本 %s（客户端请求 %s）", client.Name, client.Version, version, requested)
	s.reply(r, initializeResult{
		ProtocolVersion: version,
		ServerInfo:      s.info,
		Instructions:    s.instructions,
	})
}

func (s *Server) toolsList(r *request) {
	// We never hand out a cursor, so any cursor is invalid.
	if c, ok := r.params["cursor"]; ok && !IsNull(c) {
		s.sendError(r.id, CodeInvalidParams, "Invalid params: invalid cursor", nil)
		return
	}
	res := listToolsResult{Tools: s.tools}
	if r.modern {
		res.ResultType, res.TTLMs, res.CacheScope, res.Meta = resultComplete, ListTTLMs, cacheScope, s.resultMeta()
	}
	s.reply(r, res)
}

// toolsCall validates the request structure here (protocol errors), then runs the tool in its own goroutine.
// Argument problems are tool errors (isError results), so the model can correct them.
func (s *Server) toolsCall(r *request) {
	var name string
	if json.Unmarshal(r.params["name"], &name) != nil || name == "" {
		s.sendError(r.id, CodeInvalidParams, "Invalid params: name is required", nil)
		return
	}
	a := Arguments{}
	if raw, ok := r.params["arguments"]; ok && !IsNull(raw) {
		if !IsObject(raw) || json.Unmarshal(raw, &a) != nil {
			s.sendError(r.id, CodeInvalidParams, "Invalid params: arguments must be an object", nil)
			return
		}
	}
	t, ok := s.byName[name]
	if !ok {
		s.sendError(r.id, CodeInvalidParams, "Unknown tool: "+name, nil)
		return
	}
	c := s.register(r, t.Keep)
	if c == nil {
		return
	}
	c.token = progressTokenOf(r.meta[metaProgressToken])
	s.inflight.Add(1)
	go s.runTool(c, t, a, r.modern)
}

// listen (2026-07-28 subscriptions/listen): acknowledged with an empty filter, as no notification is ever sent,
// then held open until the client cancels it or goes away. Never answered.
func (s *Server) listen(r *request) {
	c := s.register(r, false)
	if c == nil {
		return
	}
	s.sendFor(c, notification{JSONRPC: "2.0", Method: "notifications/subscriptions/acknowledged",
		Params: map[string]any{
			"_meta":         map[string]any{MetaSubscriptionID: r.id},
			"notifications": struct{}{},
		}})
	go func() {
		<-c.ctx.Done()
		s.forget(c)
	}()
}

func (s *Server) methodNotFound(r *request) {
	s.sendError(r.id, CodeMethodNotFound, "Method not found: "+r.method, nil)
}

func (s *Server) resultMeta() map[string]any {
	return map[string]any{MetaServerInfo: s.info}
}

// ---- in-flight calls ---------------------------------------------------------------------------------------------

// register adds r to the in-flight table; nil (after answering the request) when its id is already in flight. keep:
// a file-writing tool, whose context outlives the start of the shutdown.
func (s *Server) register(r *request, keep bool) *call {
	s.mu.Lock()
	if _, dup := s.calls[r.key]; dup {
		s.mu.Unlock()
		s.log.Warnf("请求 id %s 还在处理中又收到同一个 id，已拒绝", r.id)
		s.sendError(r.id, CodeInvalidRequest, "Invalid Request: id is already in use by a request in progress", nil)
		return nil
	}
	parent := s.base
	if keep {
		parent = s.keep
	}
	ctx, cancel := context.WithCancel(parent)
	c := &call{id: r.id, key: r.key, ctx: ctx, cancel: cancel, keep: keep}
	s.calls[r.key] = c
	s.mu.Unlock()
	return c
}

// forget removes c from the table (its id may be reused from then on).
func (s *Server) forget(c *call) {
	s.mu.Lock()
	if s.calls[c.key] == c {
		delete(s.calls, c.key)
	}
	s.mu.Unlock()
}

func (s *Server) cancelCall(key, reason string) {
	s.mu.Lock()
	c := s.calls[key]
	delete(s.calls, key)
	s.mu.Unlock()
	if c == nil {
		return
	}
	c.mu.Lock()
	c.cancelled = true
	c.mu.Unlock()
	c.cancel()
	if reason != "" {
		reason = "：" + reason
	}
	s.log.Infof("请求 %s 已被客户端取消%s", c.id, reason)
}

// finish sends the final message of c unless it was canceled. The id is released before the write, so a client
// that reuses it right after reading the response is not refused.
func (s *Server) finish(c *call, msg any) {
	s.forget(c)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancelled || c.finished {
		return
	}
	c.finished = true
	s.write(msg)
}

// sendFor sends an intermediate message (progress, acknowledgement) of c; false when c is canceled or finished.
func (s *Server) sendFor(c *call, msg any) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancelled || c.finished {
		return false
	}
	return s.write(msg)
}

func (s *Server) runTool(c *call, t *Tool, a Arguments, modern bool) {
	defer s.inflight.Done()
	defer c.cancel()
	defer func() {
		if p := recover(); p != nil {
			s.log.Errorf("工具 %s 内部错误: %v\n%s", t.Name, p, debug.Stack())
			s.finish(c, response{JSONRPC: "2.0", ID: c.id,
				Error: &rpcError{Code: CodeInternalError, Message: fmt.Sprintf("Internal error: %v", p)}})
		}
	}()
	inv := Call{Context: c.ctx, ID: c.id}
	if c.token != nil {
		inv.Progress = func(value, total float64, message string) bool {
			params := progressParams{ProgressToken: c.token, Progress: value, Total: total, Message: message}
			return s.sendFor(c, notification{JSONRPC: "2.0", Method: "notifications/progress", Params: params})
		}
	}
	res, after := t.Invoke(inv, a)
	if modern {
		res.ResultType, res.Meta = resultComplete, s.resultMeta()
	}
	s.finish(c, response{JSONRPC: "2.0", ID: c.id, Result: res})
	if after != nil {
		after()
	}
}

func (s *Server) reply(r *request, result any) {
	s.write(response{JSONRPC: "2.0", ID: r.id, Result: result})
}

func (s *Server) sendError(id json.RawMessage, code int, message string, data any) {
	s.write(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message, Data: data}})
}

// write puts one message on out as one line. All output goes through here, under one lock.
func (s *Server) write(msg any) bool {
	line, err := EncodeJSON(msg)
	if err != nil {
		s.log.Errorf("MCP 消息编码失败: %v", err)
		return false
	}
	line = append(line, '\n')
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if s.closed.Load() {
		return false
	}
	if _, err := s.w.Write(line); err != nil {
		if !s.wfail {
			s.log.Errorf("写标准输出失败: %v", err)
			s.wfail = true
		}
		return false
	}
	return true
}

// clip shortens a received line for a log message.
func clip(b []byte) string {
	const n = 200
	if len(b) <= n {
		return string(b)
	}
	cut := n
	for cut > 0 && (b[cut]&0xC0) == 0x80 {
		cut--
	}
	return string(b[:cut]) + "…"
}
