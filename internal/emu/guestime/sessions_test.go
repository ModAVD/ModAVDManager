package guestime

import (
	"context"
	"errors"
	"slices"
	"testing"

	"modavd/internal/typing"
)

type fakeTyping struct {
	log  *[]string
	name string
	gone bool
	errs []error // of the next Sends
}

func (f *fakeTyping) Alive() bool { return !f.gone }
func (f *fakeTyping) Close()      { *f.log = append(*f.log, "close "+f.name) }
func (f *fakeTyping) Send(_ context.Context, ops []typing.Op) (err error) {
	if len(f.errs) > 0 {
		err, f.errs = f.errs[0], f.errs[1:]
	}
	*f.log = append(*f.log, f.name+" "+ops[0].Text)
	return err
}

func TestSessions(t *testing.T) {
	var log []string
	var next []*fakeTyping
	defer func(f func(context.Context, int, string) (connection, error)) { connect = f }(connect)
	connect = func(context.Context, int, string) (connection, error) {
		if len(next) == 0 {
			return nil, ErrInUse
		}
		c := next[0]
		next = next[1:]
		c.log = &log
		return c, nil
	}
	boom := errors.New("write failed")
	s := &Sessions{}
	send := func(qemu int, text string) error {
		return s.Send(t.Context(), 3, qemu, 1, "s", []typing.Op{{Text: text}})
	}
	check := func(step string, got, want error, lines ...string) {
		t.Helper()
		if !errors.Is(got, want) || !slices.Equal(log, lines) {
			t.Fatalf("%s: %v, %q", step, got, log)
		}
		log = nil
	}
	check("the window has it", send(1, "x"), ErrInUse)
	a := &fakeTyping{name: "a", errs: []error{nil, ErrNoField}}
	next = []*fakeTyping{a}
	check("first", send(1, "1"), nil, "a 1")
	check("no field keeps the connection", send(1, "2"), ErrNoField, "a 2")
	check("the same connection", send(1, "3"), nil, "a 3")
	// it ends just as something is sent: that was not sent, and goes once more
	a.errs, next = []error{ErrClosed}, []*fakeTyping{{name: "b"}}
	check("ended", send(1, "4"), nil, "a 4", "close a", "b 4")
	// another failure: a part may have arrived, so it is not repeated
	s.at(3).conn.(*fakeTyping).errs, next = []error{boom}, []*fakeTyping{{name: "c"}, {name: "d"}, {name: "e"}}
	check("broken", send(1, "5"), boom, "b 5", "close b")
	check("and a new one", send(1, "6"), nil, "c 6")
	check("the instance was started again", send(2, "7"), nil, "close c", "d 7")
	s.at(3).conn.(*fakeTyping).gone = true
	check("gone since", send(2, "8"), nil, "close d", "e 8")
	s.Close(3)
	check("done", nil, nil, "close e")
	s.Close(3)
	(*Sessions)(nil).Close(3)
	check("nothing to end", nil, nil)
}
