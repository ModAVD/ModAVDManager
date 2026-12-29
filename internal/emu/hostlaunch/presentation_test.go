package hostlaunch

import (
	"os"
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestPresentationKeepsEngineFPSAndSoundRulesTogether(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		engine                 engine.Kind
		fps, normalized, audio string
		window                 bool
		logContains            string
	}{
		{"classic headless", engine.Classic, "36", "30", "no", false, "声音只在带窗口时开启"},
		{"classic windowed", engine.Classic, "36", "30", "yes", true, "带声卡"},
		{"next repairs invalid FPS", engine.Next, "invalid", "60", "yes", true, "新引擎，无头"},
		{"next preserves valid FPS", engine.Next, "173", "173", "no", false, "不带声卡（-no-audio）"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const index = 3
			r := &root.Root{Dir: t.TempDir()}
			dir := avd.Dir(r, index)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			c := avd.NewIni()
			c.Set("hw.lcd.vsync", tc.fps)
			c.Set("hw.gpu.mode", "host")
			if err := avd.WriteIni(avd.ConfigPath(r, index), c); err != nil {
				t.Fatal(err)
			}
			if err := r.EditInstanceMeta(index, func(meta *jsonord.Obj) error {
				meta.Set(avd.SoundKey, jsonord.NewString(string(avd.SoundWindow)))
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			in := &avd.Instance{Index: index, Engine: tc.engine, Config: c, Name: root.AvdName(index), Dir: dir}
			var messages []string
			log := logx.New(func(_ logx.Level, msg string) { messages = append(messages, msg) })
			plan, err := ApplyPresentation(r, in, instsettings.Defaults(), tc.engine, tc.window, log, func() (string, string) { return "", "test" })
			if err != nil {
				t.Fatal(err)
			}
			if plan.Headless == tc.window || plan.Sound != (tc.audio == "yes") || plan.GPUMode != "host" {
				t.Fatal(plan)
			}
			cfg, err := avd.ReadIni(avd.ConfigPath(r, index))
			if err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]string{"hw.lcd.vsync": tc.normalized, "hw.audioInput": tc.audio, "hw.audioOutput": tc.audio} {
				if got := cfg.Value(key); got != want {
					t.Errorf("%s = %s; want %s", key, got, want)
				}
			}
			env := plan.LogAndEnvironment(in, tc.engine, 4096, instsettings.Settings{}, []string{"REGION=1"}, []string{"--test"}, log)
			wantEnv := []string{"REGION=1"}
			if tc.engine == engine.Classic && root.CurrentPlatform().Windows() {
				wantEnv = append(wantEnv, instsettings.IRQChipEnv+"=2")
			}
			if !slices.Equal(wantEnv, env) {
				t.Errorf("env = %v; want %v", env, wantEnv)
			}
			if last := messages[len(messages)-1]; !strings.Contains(last, tc.logContains) || !strings.HasSuffix(last, "emulator --test") {
				t.Errorf("launch log: %q", last)
			}
		})
	}
}
