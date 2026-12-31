package guestime

import (
	"encoding/binary"
	"io"

	"modavd/internal/typing"
)

// DisplayRelayArg is internal to the Manager executable. The window never
// inherits the ADB transport or the private home.
const DisplayRelayArg = "__next-ime"

const (
	commitOK byte = iota
	commitNoFocus
	commitUnavailable
	commitUnconfirmed
)

// Each request contains just one bounded UTF-8 commit. One status byte is
// returned. A broken connection never causes a request to be replayed.
func serveCommits(stream io.ReadWriter, commit func(typing.Op) byte) error {
	var length [4]byte
	for {
		if _, err := io.ReadFull(stream, length[:]); err != nil {
			return err
		}
		n := binary.BigEndian.Uint32(length[:])
		if n == 0 || n > 1024 {
			return errPeer
		}
		text := make([]byte, n)
		_, err := io.ReadFull(stream, text)
		op := typing.Op{Text: string(text)}
		clear(text)
		if err != nil || typing.Check([]typing.Op{op}) != nil {
			return errPeer
		}
		status := commit(op)
		if n, err := stream.Write([]byte{status}); err != nil || n != 1 {
			return errPeer
		}
		if status == commitUnconfirmed {
			return errPeer
		}
	}
}
