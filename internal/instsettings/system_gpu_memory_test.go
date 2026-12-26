package instsettings

import (
	"strings"
	"testing"

	"modavd/internal/engine"
)

// Only Windows recommends it: KVM may fail to map the memory. A written choice always wins.
func TestNextSystemGPUMemory(t *testing.T) {
	for p, want := range map[engine.ProcessModel]string{
		engine.WindowsNextProcess: "on", engine.LinuxNextProcess: "off", engine.DarwinNextProcess: "off",
	} {
		if got := systemGPUMemoryAutoFor(p); got.value != want {
			t.Errorf("process %v: auto is %s, want %s", p, got.value, want)
		}
	}
	dir, auto := t.TempDir(), systemGPUMemoryAuto.value
	for val, want := range map[string]string{"auto": auto, "on": "on", "off": "off", "bad": auto} {
		write(t, dir, "[emulator]\nnext_system_gpu_memory = \""+val+"\"\n")
		if s, w := Load(dir, noEnv); s.NextSystemGPUMemory != want || (len(w) != 0) != (val == "bad") {
			t.Errorf("%s: %s %v", val, s.NextSystemGPUMemory, w)
		}
	}
	if strings.Contains(string(Template(engine.Classic)), "next_system_gpu_memory") {
		t.Error("the classic engine's template has it")
	}
	inNext := strings.Contains(string(Template(engine.Next)), "# next_system_gpu_memory = \"auto\"   # auto | on | off\n")
	if want := engine.Next.Runtime().Process != engine.DarwinNextProcess; inNext != want {
		t.Errorf("in the new engine's template: %v, want %v", inNext, want)
	}
}
