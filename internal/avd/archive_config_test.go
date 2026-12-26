package avd

import (
	"testing"

	"modavd/internal/engine"
	"modavd/internal/errs"
)

func TestArchivedNextConfigPreservesHistoricalFPS(t *testing.T) {
	spec, _ := engine.For(engine.Next)
	opts := CreateOptions{Engine: engine.Next, MemoryMB: 4096, CPU: 4, DataPartitionGB: 32, FPS: 173}
	cfg, err := ConfigForArchivedInstance(7, spec, opts)
	if err != nil || cfg.Value("hw.lcd.vsync") != "173" {
		t.Fatalf("restore did not retain 173 Hz: %v", err)
	}
	if _, e := configForNewInstance(7, spec, &opts, false); errs.CodeOf(e) != errs.InvalidArgument {
		t.Fatalf("new configuration accepted an off-menu refresh rate: %v", e)
	}
	opts.FPS = 1001
	if _, e := ConfigForArchivedInstance(7, spec, opts); errs.CodeOf(e) != errs.InvalidArgument {
		t.Fatalf("archive accepted a rate that cannot boot: %v", e)
	}
}
