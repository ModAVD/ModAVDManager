//go:build linux

package guestctl

import (
	"errors"
	"testing"
)

func TestBootWorkAnswer(t *testing.T) {
	const id = "0123456789abcdef"
	w := newBootWork("quiet modavd.work=dldisk:on,reswatch:off,netprobe:on")
	ask := func() WorkResult {
		_, r, _, ok := parseReply("OK "+id+" boot=x"+w.answer(), id)
		if !ok || r["boot"] != "x" {
			t.Fatalf("%q", w.answer())
		}
		got := WorkResult{}
		for name, value := range r {
			if part, ok := parsePart(value); ok {
				got[name] = part
			}
		}
		return got
	}
	if got := ask(); len(got) != 3 || got.PendingNames() != "dldisk netprobe reswatch" {
		t.Errorf("before the boot: %+v", got)
	}
	w.do(DownloadDisk, func() (WorkPart, error) { return WorkPart{Code: 2, Out: "x"}, nil })
	w.do(ResourceWatch, w.resourceWatch) // off: nothing runs
	w.do(NetProbe, func() (WorkPart, error) { return WorkPart{}, errors.New("no script") })
	w.do(Prefetch, func() (WorkPart, error) { t.Error("nobody asked for this"); return WorkPart{}, nil })
	if got := ask(); len(got) != 2 || got[DownloadDisk].Code != 2 || got[ResourceWatch] != (WorkPart{}) {
		t.Errorf("after it: %+v", got)
	}
	if w := newBootWork("quiet"); w.answer() != "" {
		t.Errorf("a launch that asked for nothing: %q", w.answer())
	}
}
