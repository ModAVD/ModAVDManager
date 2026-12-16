package guestpatch

import (
	"bytes"
	"encoding/hex"
	"fmt"

	"modavd/internal/playstore"
)

// PlayLibrary is for the x86_64 API 37 Play KernelSU module only. Source
// identifies a file inside system.img's super partition; GuestPath is the
// mount destination (not necessarily /<partition>/<path>). Never feed these
// to the classic after-boot or writable-overlay paths.
type PlayLibrary struct {
	Source    playstore.File
	GuestPath string
	FixSHA256 string
	edits     []playEdit
}

type playEdit struct {
	offset        int    // file offset; .text VA equals offset on these builds
	before, after string // complete, same-length instruction(s) or data, in hex
}

// PlayLibraries selects the copies installed in the Play module. The
// classic HealthMonitor switch has no counterpart in this build.
func PlayLibraries(o Options) []PlayLibrary {
	libs := []PlayLibrary{playVulkan()}
	if o.NDKTable {
		libs = append(libs, playNDKTable())
	}
	return libs
}

// Patch never writes to the original. A different build, partial patch or
// stale table must not produce an installable copy.
func (p PlayLibrary) Patch(original []byte) ([]byte, error) {
	if int64(len(original)) != p.Source.Size || SHA256Hex(original) != p.Source.SHA256 {
		return nil, fmt.Errorf("%s: unexpected original", p.Source.Name)
	}
	out := bytes.Clone(original)
	end := 0
	for _, e := range p.edits {
		old, err1 := hex.DecodeString(e.before)
		newBytes, err2 := hex.DecodeString(e.after)
		if err1 != nil || err2 != nil || len(old) == 0 || len(newBytes) != len(old) ||
			e.offset < end || e.offset > len(out)-len(old) || !bytes.Equal(out[e.offset:e.offset+len(old)], old) {
			return nil, fmt.Errorf("%s: invalid edit at %#x", p.Source.Name, e.offset)
		}
		end = e.offset + len(old)
		copy(out[e.offset:end], newBytes)
	}
	if len(p.edits) == 0 || SHA256Hex(out) != p.FixSHA256 {
		return nil, fmt.Errorf("%s: unexpected patched digest", p.Source.Name)
	}
	return out, nil
}
