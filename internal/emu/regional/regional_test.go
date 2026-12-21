package regional

import "testing"

func TestParseGuest(t *testing.T) {
	g, msg := ParseGuest("language=zh-CN,en-US\r\ntime_zone=Asia/Shanghai\r\n")
	if msg != "" || g == nil || g.Language != "zh-CN" || g.TimeZone != "Asia/Shanghai" {
		t.Fatalf("got %+v %q", g, msg)
	}
	g, msg = ParseGuest("language=en-US\ntime_zone=null\n")
	if msg != "" || g == nil || g.Language != "en-US" || g.TimeZone != "" {
		t.Fatalf("unset tz: %+v %q", g, msg)
	}
	if g, msg := ParseGuest("language=\ntime_zone=UTC\n"); g != nil || msg == "" {
		t.Fatalf("empty language accepted: %+v %q", g, msg)
	}
	if g, msg := ParseGuest("language=en-US\n"); g != nil || msg == "" {
		t.Fatalf("missing time_zone accepted: %+v %q", g, msg)
	}
}

func TestPropertyValue(t *testing.T) {
	for in, want := range map[string]string{
		"  zh-CN  ": "zh-CN",
		"null":      "",
		"undefined": "",
		"":          "",
	} {
		if got := PropertyValue(in); got != want {
			t.Errorf("PropertyValue(%q) = %q, want %q", in, got, want)
		}
	}
}
