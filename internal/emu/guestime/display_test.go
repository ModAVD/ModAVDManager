package guestime

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"

	"modavd/internal/typing"
)

type channel struct {
	io.Reader
	io.Writer
}

func TestCommitRelay(t *testing.T) {
	packet := func(text string) []byte {
		return append(binary.BigEndian.AppendUint32(nil, uint32(len(text))), text...)
	}
	for _, tc := range []struct {
		body   []byte
		count  int
		status byte
	}{
		{append(packet("中文"), packet("验证")...), 2, commitOK},
		{packet("中文"), 1, commitNoFocus},
		{append(packet("中文"), packet("验证")...), 1, commitUnconfirmed},
		{packet(""), 0, 0}, {packet("broken\xff"), 0, 0}, {packet("\x00"), 0, 0}, {packet("broken")[:5], 0, 0},
		{packet(string(bytes.Repeat([]byte{'z'}, 1025))), 0, 0},
	} {
		var ack bytes.Buffer
		var got []string
		err := serveCommits(channel{bytes.NewReader(tc.body), &ack}, func(op typing.Op) byte { got = append(got, op.Text); return tc.status })
		if err == nil || len(got) != tc.count || !bytes.Equal(ack.Bytes(), bytes.Repeat([]byte{tc.status}, tc.count)) {
			t.Fatal("bad framing")
		}
		if tc.count > 0 && got[0] != "中文" || tc.count > 1 && got[1] != "验证" {
			t.Fatal("commit order")
		}
	}
}
