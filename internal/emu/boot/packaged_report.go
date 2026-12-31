// SPDX-License-Identifier: AGPL-3.0-or-later
package boot

import (
	"bytes"
	"errors"
	"os"
	"regexp"
	"strconv"
)

const (
	packagedReportRead   = 64 << 10
	packagedReportLine   = 512
	packagedReportAnchor = 32
)

// PackagedBootReport reads only complete records appended to this launch's
// engine log. It is a hint for restoring ADB, not a readiness result.
type PackagedBootReport struct {
	path                       string
	file                       os.FileInfo
	offset, size               int64
	anchor, line               []byte
	discard, invalid, reported bool
}

// NewPackagedBootReport must be called immediately before spawning the
// launcher. Windows log names have one-second resolution and the launcher
// appends, so reading from the start could see an earlier boot's report.
func NewPackagedBootReport(path string) *PackagedBootReport {
	r := &PackagedBootReport{path: path}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return r
	}
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	r.file, r.offset, r.size = fi, fi.Size(), fi.Size()
	if !r.saveAnchor(f) {
		return nil
	}
	if len(r.anchor) != 0 {
		r.discard = r.anchor[len(r.anchor)-1] != '\n'
	}
	return r
}

// Remember the last bytes before the read offset as well as the file ID.
// A same-file truncation followed by regrowth can otherwise look like append.
func (r *PackagedBootReport) saveAnchor(f *os.File) bool {
	r.anchor = make([]byte, min(r.offset, packagedReportAnchor))
	if len(r.anchor) == 0 {
		return true
	}
	_, err := f.ReadAt(r.anchor, r.offset-int64(len(r.anchor)))
	return err == nil
}

func (r *PackagedBootReport) anchorMatches(f *os.File) bool {
	if len(r.anchor) == 0 {
		return true
	}
	var got [packagedReportAnchor]byte
	b := got[:len(r.anchor)]
	_, err := f.ReadAt(b, r.offset-int64(len(b)))
	return err == nil && bytes.Equal(b, r.anchor)
}

// Stock goldfish prints warning severity and flushes this magic message.
// Its verbose sink adds HH:MM:SS.ffffff, TID and the originating basename.
var packagedReportPattern = regexp.MustCompile(`^(?:WARNING|[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{6} [0-9]+ WARNING guest_status\.cc(?::[0-9]+)?) \| Boot completed in ([0-9]{1,19}) ms$`)

// The launcher's log on Windows ends its lines with CR CR LF.
func packagedReportRecord(line []byte) bool {
	line = bytes.TrimRight(line, "\r")
	fields := packagedReportPattern.FindSubmatch(line)
	if len(fields) != 2 {
		return false
	}
	_, err := strconv.ParseInt(string(fields[1]), 10, 64)
	return err == nil
}

// Reported consumes newly appended bytes a bounded chunk at a time. Keep a
// partial line until its newline; ignore a line already in progress before
// the launch or too long to be the report. Check identity/size again even
// after observing a marker, so a removed or truncated log is not retained.
func (r *PackagedBootReport) Reported() bool {
	if r == nil || r.invalid {
		return false
	}
	f, err := os.Open(r.path)
	if err != nil {
		r.invalid = r.file != nil || !errors.Is(err, os.ErrNotExist)
		return false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() < r.size || r.file != nil && !os.SameFile(r.file, fi) || !r.anchorMatches(f) {
		r.invalid = true
		return false
	}
	r.file, r.size = fi, fi.Size()
	if r.reported || r.offset == r.size {
		return r.reported
	}
	var block [packagedReportRead]byte
	b := block[:min(r.size-r.offset, packagedReportRead)]
	n, err := f.ReadAt(b, r.offset)
	if err != nil || n != len(b) {
		r.invalid = true
		return false
	}
	for _, ch := range b {
		if ch == '\n' {
			if !r.discard && packagedReportRecord(r.line) {
				r.reported = true
			}
			r.line, r.discard = r.line[:0], false
		} else if !r.discard {
			if len(r.line) == packagedReportLine {
				r.line, r.discard = r.line[:0], true
			} else {
				r.line = append(r.line, ch)
			}
		}
	}
	r.offset += int64(n)
	// Keep the actual bytes just read, not another read of a possibly changed file.
	if n >= packagedReportAnchor {
		r.anchor = append(r.anchor[:0], b[n-packagedReportAnchor:]...)
	} else {
		r.anchor = append(r.anchor, b...)
		if extra := len(r.anchor) - packagedReportAnchor; extra > 0 {
			copy(r.anchor, r.anchor[extra:])
			r.anchor = r.anchor[:packagedReportAnchor]
		}
	}
	return r.reported
}
