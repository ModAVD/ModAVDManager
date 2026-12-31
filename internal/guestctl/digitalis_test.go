package guestctl

import (
	"strings"
	"testing"
)

func TestDigitalisTry(t *testing.T) {
	arg := DigitalisTry()
	id, ok := strings.CutPrefix(arg, DigitalisTryArg)
	if !ok || !validID(id) || arg == DigitalisTry() {
		t.Fatalf("%q", arg)
	}
	if got := digitalisTry("quiet modavd.digitalis=" + strings.Repeat("a", 64) + " " + arg + " x=y\n"); got != id {
		t.Errorf("%q, want %q", got, id)
	}
	for _, line := range []string{"", DigitalisTryArg, "x" + arg, arg + "0", DigitalisTryArg + "../../../../etc/x"} {
		if got := digitalisTry(line); got != "" {
			t.Errorf("%q gave %q", line, got)
		}
	}
}
