//go:build windows

package framegen

import "testing"

func TestParseCapabilities(t *testing.T) {
	out := "SL some line\r\n" + `{"dlss":{"adapter_name":"x","available":true,"max_multiplier":2},"dlss_sr":{"available":true,"max_multiplier":1},"schema":1,"xess":{"available":true,"max_multiplier":9}}` + "\r\n"
	caps, err := ParseCapabilities([]byte(out))
	if err != nil || caps[DLSS] != (Capability{true, 2}) || caps[XeSS] != (Capability{true, 4}) {
		t.Fatalf("%+v, %v", caps, err)
	}
	caps, err = ParseCapabilities([]byte(`{"dlss":{"available":false,"max_multiplier":0},"xess":{"available":true,"max_multiplier":1}}`))
	if err != nil || caps[DLSS].Available || caps[XeSS].Available {
		t.Fatalf("cannot: %+v, %v", caps, err)
	}
	if _, err := ParseCapabilities([]byte("no answer")); err == nil {
		t.Fatal("accepted no answer")
	}
}

func TestHasTransportNeedsTheMarker(t *testing.T) {
	if HasTransport(`C:\Windows\System32\cmd.exe`) || HasTransport(`C:\does\not\exist.exe`) {
		t.Fatal("a program without the marker")
	}
}
