package instsettings

import (
	"strings"
	"testing"

	"modavd/internal/engine"
)

func TestCCDTOML(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[host]\nqos_boost = false # keep\n[guest]\nnext_kernelsu = \"off\"\n")
	for _, mode := range []string{"off", "balanced", "0", "1", "auto"} {
		if err := Save(dir, engine.Next, [][2]string{{KeyCCDAffinity, mode}}); err != nil {
			t.Fatal(err)
		}
		s, w := Load(dir, nil)
		if len(w) > 0 || s.CCDAffinity != mode || s.QoSBoost || s.NextKernelSU != "off" || !strings.Contains(readFile(t, dir), "# keep") {
			t.Fatalf("%q: %s %v", mode, readFile(t, dir), w)
		}
	}
	for _, bad := range []string{`"00"`, `"-1"`, `"0,1"`, `"64"`, `"yes"`, "0", "true"} {
		write(t, dir, "[host]\nccd_affinity = "+bad+"\n")
		s, w := Load(dir, nil)
		if len(w) == 0 || !s.Invalid(KeyCCDAffinity) || s.CCDAffinity != AutoValue {
			t.Fatalf("accepted %s", bad)
		}
	}
	if strings.Contains(string(Template(engine.Classic)), "ccd_affinity") {
		t.Fatal("classic template")
	}
	if got := strings.Contains(string(Template(engine.Next)), "ccd_affinity"); got != engine.SupportsCCDAffinity(engine.Next.Runtime().Process) {
		t.Fatal("template capability")
	}
}
