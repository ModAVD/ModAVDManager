//go:build windows

package win

import (
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

// What this computer is connected to is not known to the test (a build machine may have none), only its form.
func TestNetworks(t *testing.T) {
	list, err := Networks(10 * time.Second)
	if err != nil {
		t.Skipf("no Network List Manager here: %v", err)
	}
	form := regexp.MustCompile(`^\{[0-9A-F]{8}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{12}\}$`)
	for k, n := range list {
		if !form.MatchString(n.Adapter) || !form.MatchString(n.ID) || strings.ContainsRune(n.Name, 0) {
			t.Errorf("%d: adapter %v, network %v, public %v", k, form.MatchString(n.Adapter), form.MatchString(n.ID), n.Public)
		}
	}
}

func TestNetworksAskedOnce(t *testing.T) {
	networksAsked.Store(true)
	defer networksAsked.Store(false)
	if _, err := Networks(time.Second); err == nil {
		t.Fatal("asked again while a request is open")
	}
}

// Asking again right after an answer is no second request beside the first.
func TestNetworksAskedAgain(t *testing.T) {
	ask := func() ([]Network, error) { return nil, nil }
	for n := range 20000 {
		if _, err := networksBy(ask, 10*time.Second); err != nil {
			t.Fatalf("request %d: %v", n, err)
		}
	}
}

func TestGUIDText(t *testing.T) {
	g := syscall.GUID{Data1: 0xdcb00c01, Data2: 0x70f, Data3: 0x4a9b, Data4: [8]byte{0x0d, 0x69, 0x09, 0x9f, 0xdb, 0xa5, 0x72, 0x3b}}
	if got := guidText(g); got != "{DCB00C01-070F-4A9B-0D69-099FDBA5723B}" {
		t.Fatal(got)
	}
}
