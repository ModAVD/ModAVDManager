package logx

import (
	"bytes"
	"strings"
)

// The name and address of a phone (internal/phone) are written into this computer's log, where the user may need them,
// and into nothing that leaves it. Private marks such a part of a message; the problem report strips it (StripPrivate).
const (
	privateOpen  = "〔仅本机："
	privateClose = "〕"
	privateGone  = "〔仅本机〕"
)

// Private is text to be put into a log message that must not leave this computer.
func Private(text string) string {
	return privateOpen + strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r == '〔' || r == '〕' {
			return -1
		}
		return r
	}, text) + privateClose
}

// StripPrivate takes every Private part out of a log. tail: data is only the end of the log, so its first line may
// begin inside such a part. A part whose end is missing (the last line is still being written) goes to the line's end.
func StripPrivate(data []byte, tail bool) []byte {
	open, end := []byte(privateOpen), []byte(privateClose)
	if tail {
		line := data
		if n := bytes.IndexByte(data, '\n'); n >= 0 {
			line = data[:n]
		}
		if n := bytes.Index(line, end); n >= 0 && !bytes.Contains(line[:n], open) {
			data = data[n+len(end):]
		}
	}
	if !bytes.Contains(data, open) {
		return data
	}
	var out bytes.Buffer
	for {
		n := bytes.Index(data, open)
		if n < 0 {
			out.Write(data)
			return out.Bytes()
		}
		out.Write(data[:n])
		out.WriteString(privateGone)
		data = data[n+len(open):]
		stop, eol := bytes.Index(data, end), bytes.IndexByte(data, '\n')
		switch {
		case stop >= 0 && (eol < 0 || stop < eol):
			data = data[stop+len(end):]
		case eol >= 0:
			data = data[eol:]
		default:
			return out.Bytes()
		}
	}
}
