package phone

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

type ctx = context.Context

const (
	maxViewers       = 2 // phones that see a moving picture at the same time
	maxRemoteViewers = 1 // the same for those that come through the module: they take no place of the LAN's
	maxEvents        = 6 // event streams of one phone: its open tabs, and connections that broke unnoticed

	aliveEvery = 10 * time.Second
	pingEvery  = 15 * time.Second
	stateEvery = 200 * time.Millisecond // not more often than this
	lostAfter  = 5 * time.Second        // without a picture
	writeTime  = 10 * time.Second       // for a phone to take what it was sent
	goodbye    = 500 * time.Millisecond // for it to hear why it is cut off
)

// The kinds of message on the picture stream.
const (
	kindAlive = 0
	kindSize  = 1
	kindFrame = 2
	kindEnd   = 3
)

// stream is one long answer to a phone: the events, or the picture of one instance.
type stream struct {
	device string
	index  int // the instance whose picture it is; -1: events
	port   *port
	seq    time.Time
	kick   chan struct{}
	over   chan struct{} // closed by end
	rc     *http.ResponseController

	mu     sync.Mutex
	ended  bool
	why    string
	layout string
	tag    string
}

// Bind each new layout to this particular stream. A reconnect or takeover
// retires the tag even when Android is still showing exactly the same frame.
func (st *stream) publishLayout(layout string) string {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.layout, st.tag = layout, ""
	if layout != "" {
		st.tag = strconv.FormatInt(st.seq.UnixNano(), 36) + "." + layout
	}
	return st.tag
}

func (s *Server) checkScreen(device string, index int, tag string) ScreenCheck {
	return func(layout string) bool {
		if tag == "" || layout == "" {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for st := range s.streams {
			if st.device != device || st.index != index {
				continue
			}
			st.mu.Lock()
			match := !st.ended && st.tag == tag && st.layout == layout
			st.mu.Unlock()
			if match {
				return true
			}
		}
		return false
	}
}

func (st *stream) wake() {
	select {
	case st.kick <- struct{}{}:
	default:
	}
}

// end tells the stream to stop. A phone that takes nothing any more is not waited for: what is being written now fails
// after a moment.
func (st *stream) end(why string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.ended {
		return
	}
	st.ended, st.why = true, why
	close(st.over)
	st.rc.SetWriteDeadline(time.Now().Add(goodbye))
}

// write sends data unless the stream has been ended; last is for the goodbye itself.
func (st *stream) write(w http.ResponseWriter, data []byte, last bool) error {
	st.mu.Lock()
	if st.ended && !last {
		st.mu.Unlock()
		return errors.New("ended")
	}
	if !st.ended {
		st.rc.SetWriteDeadline(time.Now().Add(writeTime))
	}
	st.mu.Unlock()
	if _, err := w.Write(data); err != nil {
		return err
	}
	if err := st.rc.Flush(); err != nil {
		return err
	}
	// It was for this message only. With HTTP/2 a time that has come ends the stream, also when there is nothing to write.
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.ended {
		st.rc.SetWriteDeadline(time.Time{})
	}
	return nil
}

func (st *stream) reason() (string, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.why, st.ended
}

func (s *Server) newStream(w http.ResponseWriter, r *http.Request, d device, index int) *stream {
	st := &stream{device: d.ID, index: index, seq: time.Now(), kick: make(chan struct{}, 1), over: make(chan struct{}),
		rc: http.NewResponseController(w)}
	if p := portOf(r); slices.Contains(s.ports, p) || slices.Contains(s.remote.ports, p) {
		st.port = p
	}
	return st
}

// join registers st, unless the phone has lost its key, or the port was closed, since the request was let in.
func (s *Server) join(st *stream) *Refusal {
	if s.set.deviceByID(st.device) == nil {
		return refuse(401, "unpaired")
	}
	if st.port == nil {
		return refuse(403, "closed")
	}
	s.streams[st] = true
	return nil
}

func (s *Server) leave(st *stream) {
	s.mu.Lock()
	delete(s.streams, st)
	s.mu.Unlock()
	if st.index >= 0 {
		s.opt.Changed()
	}
}

// ---- events ------------------------------------------------------------------------------------------------------

func (s *Server) events(w http.ResponseWriter, r *http.Request, d device) {
	s.mu.Lock()
	st := s.newStream(w, r, d, -1)
	no := s.join(st)
	if no == nil {
		var mine []*stream
		for o := range s.streams {
			if o.device == d.ID && o.index < 0 {
				mine = append(mine, o)
			}
		}
		if len(mine) > maxEvents {
			slices.SortFunc(mine, func(a, b *stream) int { return a.seq.Compare(b.seq) })
			mine[0].end("")
		}
	}
	s.mu.Unlock()
	if no != nil {
		answer(w, no)
		return
	}
	defer s.leave(st)

	s.renewCookie(w, r, d)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	lastAnswer(h, r)
	w.WriteHeader(http.StatusOK)
	if st.write(w, []byte("retry: 1500\n\n"), false) != nil {
		return
	}
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	last := ""
	for {
		if data, err := s.stateFor(r.Context(), d.ID); err == nil && data != last {
			if st.write(w, []byte("event: state\ndata: "+data+"\n\n"), false) == nil {
				last = data
			}
		}
		if !s.pause(r, st, stateEvery) {
			s.bye(w, st)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-st.over:
			s.bye(w, st)
			return
		case <-st.kick:
		case <-ping.C:
			if st.write(w, []byte("event: ping\ndata: {}\n\n"), false) != nil {
				s.bye(w, st)
				return
			}
		}
	}
}

// lastAnswer: the connection is over after this answer. Not the one to the module, which all its phones share (HTTP/2 takes
// this header as the end of the whole connection).
func lastAnswer(h http.Header, r *http.Request) {
	if portOf(r).via == "" {
		h.Set("Connection", "close")
	}
}

// bye says why the events end, when there is a reason to tell.
func (s *Server) bye(w http.ResponseWriter, st *stream) {
	if why, ended := st.reason(); ended && why != "" {
		st.write(w, []byte(`event: bye`+"\n"+`data: {"why":"`+why+`"}`+"\n\n"), true)
	}
}

// stateFor is the state event for a phone: what GET /r/state says now.
func (s *Server) stateFor(ctx ctx, id string) (string, error) {
	list, err := s.opt.Backend.Instances(ctx)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	d := s.set.deviceByID(id)
	if d == nil {
		s.mu.Unlock()
		return "", errors.New("gone")
	}
	body := stateBody{d.state(), some(list)}
	s.mu.Unlock()
	data, err := json.Marshal(body)
	return string(data), err
}

// pause waits; false when the stream or the request has ended meanwhile.
func (s *Server) pause(r *http.Request, st *stream, d time.Duration) bool {
	if d <= 0 {
		d = 0
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-st.over:
	case <-r.Context().Done():
	}
	if _, ended := st.reason(); ended || r.Context().Err() != nil {
		return false
	}
	return true
}

// ---- the picture -------------------------------------------------------------------------------------------------

func (s *Server) heldByOther(i int, device string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.holder(i, device) != nil
}

// holder is the stream of another phone that shows instance i.
func (s *Server) holder(i int, device string) *stream {
	for st := range s.streams {
		if st.index == i && st.device != device {
			return st
		}
	}
	return nil
}

// watch gives the phone the picture of instance i: one phone per instance, two phones in all (and one through the module), one
// instance per phone.
func (s *Server) watch(w http.ResponseWriter, r *http.Request, d device, i int, take bool) (*stream, *Refusal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.set.deviceByID(d.ID)
	if now == nil {
		return nil, refuse(401, "unpaired")
	}
	if take && !now.Control {
		return nil, refuse(403, "view_only")
	}
	other := s.holder(i, d.ID)
	if other != nil && !take {
		return nil, refuse(409, "taken")
	}
	phones, most := map[string]bool{}, maxViewers
	if d.Via != "" {
		most = maxRemoteViewers
	}
	for o := range s.streams {
		if _, ended := o.reason(); o.index >= 0 && o.device != d.ID && o != other && !ended && (o.port.via != "") == (d.Via != "") {
			phones[o.device] = true
		}
	}
	if len(phones) >= most {
		return nil, refuse(429, "too_many")
	}
	st := s.newStream(w, r, d, i)
	if no := s.join(st); no != nil {
		return nil, no
	}
	for o := range s.streams {
		if o != st && o.index >= 0 && (o == other || o.device == d.ID) {
			o.end("taken")
			delete(s.streams, o)
		}
	}
	return st, nil
}

// message is one message of the picture stream: the length of the body, the kind, the body.
func message(kind byte, body []byte) []byte {
	out := make([]byte, 5, 5+len(body))
	binary.BigEndian.PutUint32(out, uint32(len(body)))
	out[4] = kind
	return append(out, body...)
}

func (s *Server) screen(w http.ResponseWriter, r *http.Request, d device) {
	i, ok := index(w, r)
	if !ok {
		return
	}
	edge, ok1 := number(r, "edge", 1280, minEdge, maxEdge)
	fps, ok2 := number(r, "fps", 12, 1, maxFPS)
	quality, ok3 := number(r, "q", 75, 10, maxQuality)
	take := r.URL.Query().Get("take")
	versioned := r.URL.Query().Get("layout") == "1"
	if !ok1 || !ok2 || !ok3 || take != "" && take != "1" {
		answer(w, refuse(400, "bad_request"))
		return
	}
	s.mu.Lock()
	ok = s.limitOf(d.ID).screens.take(s.now())
	s.mu.Unlock()
	if !ok {
		answer(w, refuse(429, "slow_down"))
		return
	}
	st, no := s.watch(w, r, d, i, take == "1")
	if no != nil {
		answer(w, no)
		return
	}
	defer s.leave(st)
	s.opt.Changed()

	frame, err := s.opt.Backend.Frame(r.Context(), i, edge, quality, "")
	if err != nil {
		answerError(w, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	lastAnswer(h, r)
	w.WriteHeader(http.StatusOK)

	end := func(why string) {
		if told, ended := st.reason(); ended {
			why = told
			if why == "off" || why == "expired" { // of the whole phone port, or of the key: not of the instance
				why = map[string]string{"off": "lost", "expired": "removed"}[why]
			}
		}
		st.write(w, message(kindEnd, []byte(`{"why":"`+why+`"}`)), true)
	}
	var id, layout string
	var width, height int
	sent, good := time.Now(), time.Now()
	for {
		began := time.Now()
		switch {
		case err != nil:
			var no *Refusal
			if errors.As(err, &no) {
				end("off")
				return
			}
			if time.Since(good) > lostAfter {
				end("lost")
				return
			}
		case frame.JPEG != nil:
			good = began
			var out []byte
			if frame.Width != width || frame.Height != height || (versioned && layout != frame.Layout) {
				width, height = frame.Width, frame.Height
				meta := map[string]any{"w": width, "h": height}
				if versioned {
					layout = frame.Layout
					meta["layout"] = st.publishLayout(layout)
				}
				size, _ := json.Marshal(meta)
				out = message(kindSize, size)
			}
			// the phone has taken this one, or the connection's buffer has, before the next is made
			if st.write(w, append(out, message(kindFrame, frame.JPEG)...), false) != nil {
				end("lost")
				return
			}
			id, sent = frame.ID, time.Now()
		default:
			good = began
		}
		if time.Since(sent) >= aliveEvery {
			if st.write(w, message(kindAlive, nil), false) != nil {
				end("lost")
				return
			}
			sent = time.Now()
		}
		wait := time.Second / time.Duration(fps)
		if err != nil {
			wait = 500 * time.Millisecond
		}
		if !s.pause(r, st, wait-time.Since(began)) {
			end("lost")
			return
		}
		frame, err = s.opt.Backend.Frame(r.Context(), i, edge, quality, id)
	}
}
