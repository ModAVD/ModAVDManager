package instsettings

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/logx"
)

func noEnv(string) string { return "" }

func envOf2(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func write(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.WriteFile(Path(dir), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDefaults(t *testing.T) {
	want := Settings{CCDAffinity: "auto", NextKernelSU: "on", NextTranslator: translatorAuto.value, NextInstaller: "stock", NextBalloon: "on", NextMinitouch: "on", NextWiFi: "on", NextControl: "on", NextHostComposer: "on", NextSystemGPUMemory: systemGPUMemoryAuto.value, NextGPUCheck: "on", NextCPUXSave: "on", NextCPUInvariantTSC: "on", NextGPULowLatency: "on", NextWindowGPU: "on", NextTextureCompression: "on", NextRenderMode: "auto", NextGraphicsBackend: "vulkan", NextDNS: "auto", Resolution: "auto", WHPXKernelIRQChip: IRQChipAuto, SyncIO: true, QoSBoost: true, DataPrefetch: true, DownloadDisk: true, ResourceWatch: true,
		BridgeGames: defaultBridgeGames, NDKFastSigsegv: defaultNoSigsegv, NDKDirectChain: defaultDirectChain, GfxWatchdogPatch: true, NDKTablePatch: true, LaunchPrefetch: true,
		BakeLibPatches: true}
	if got := Defaults(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Defaults() = %+v, want %+v", got, want)
	}
	// no file: auto everywhere, no warning, nothing pinned; the emulator gets the local APIC in the hypervisor (#487)
	s, warns := Load(t.TempDir(), noEnv)
	if len(warns) != 0 || s.WHPXKernelIRQChip != IRQChipAuto || !s.SyncIO || !s.QoSBoost || !s.DataPrefetch || !s.DownloadDisk || !s.ResourceWatch ||
		!s.GfxWatchdogPatch || !s.NDKTablePatch || !s.LaunchPrefetch || !s.BakeLibPatches {
		t.Fatalf("Load without file: %+v %q", s, warns)
	}
	if nd := s.Fixed(); len(nd) != 0 {
		t.Fatalf("Fixed without file: %q", nd)
	}
	for _, o := range options {
		if s.Source(o.key) != Auto {
			t.Errorf("Source(%s) = %v without file", o.key, s.Source(o.key))
		}
	}
	if env := s.EmulatorEnv(true); !reflect.DeepEqual(env, []string{"ANDROID_EMU_WHPX_KERNEL_IRQCHIP=2"}) {
		t.Fatalf("EmulatorEnv without file: %q", env)
	}
	if env := s.EmulatorEnv(false); env != nil {
		t.Fatalf("EmulatorEnv without file off Windows: %q", env)
	}
	if got := s.Origin(KeyDownloadDisk); got != "auto（这一版的推荐）" {
		t.Fatalf("Origin = %q", got)
	}
}

func TestTemplateIsAllAuto(t *testing.T) {
	tpl := string(Template(engine.Classic))
	vals, warns := parse([]byte(tpl))
	if len(vals) != 0 || len(warns) != 0 {
		t.Fatalf("template sets %v, warnings %q", vals, warns)
	}
	if !strings.HasPrefix(tpl, "# ModAVD 实例设置。改完下次开机生效；删掉这个文件等于全部 auto") {
		t.Fatalf("template head: %q", tpl[:80])
	}
	// uncommenting every switch line gives auto everywhere: nothing pinned
	var lines []string
	for _, line := range strings.Split(tpl, "\n") {
		for _, o := range options {
			if strings.HasPrefix(line, "# "+o.name()+" = ") {
				line = strings.TrimPrefix(line, "# ")
			}
		}
		lines = append(lines, line)
	}
	vals, warns = parse([]byte(strings.Join(lines, "\n")))
	wantCount := 0
	for _, o := range options {
		if inTemplate(o, engine.Classic) {
			wantCount++
		}
	}
	if len(warns) != 0 || len(vals) != wantCount {
		t.Fatalf("uncommented template: %v %q", vals, warns)
	}
	s, _ := resolve(vals, noEnv)
	if nd := s.Fixed(); len(nd) != 0 {
		t.Errorf("uncommented template pins %q", nd)
	}
	for _, o := range options {
		if !inTemplate(o, engine.Classic) {
			continue
		}
		if !vals[o.key].auto || vals[o.key].value != o.auto {
			t.Errorf("%s = %+v, want auto %q", o.key, vals[o.key], o.auto)
		}
		// each switch has its comment in both languages, then what auto is now and how to pin it, then key = "auto"
		zh, en := o.pinHint()
		if !strings.Contains(tpl, "# "+o.zh+"\n# "+o.en+"\n# "+zh+"\n# "+en+"\n# "+o.name()+` = "auto"`) {
			t.Errorf("%s: comment missing", o.key)
		}
	}
	for _, want := range []string{
		"\n# auto 现在是：开。想固定就写 true 或 false。\n# auto is now: on. To pin it, write true or false.\n# sync_io = \"auto\"\n",
		"\n# auto 现在是：交给虚拟化层，Windows 10、11 都交。想固定就写 \"on\" 或 \"off\"。\n" +
			"# auto is now: hand it to the hypervisor, on Windows 10 and 11 alike. To pin it, write \"on\" or \"off\".\n" +
			"# whpx_kernel_irqchip = \"auto\"   # auto | on | off\n",
		"\n# auto 现在是：明日方舟官服、B 服。想固定就写包名列表，比如 [\"com.hypergryph.arknights\"]，写了就整个替换推荐名单；写 [] 或 false 表示一个都不要，写 true 表示跟随推荐。\n",
	} {
		if !strings.Contains(tpl, want) {
			t.Errorf("template lacks %q:\n%s", want, tpl)
		}
	}
}

// "auto" in the file, for every kind of switch and in any case, is the same as not writing it: the recommendation,
// not pinned, "auto（…）" in the summary.
func TestAutoInFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[emulator]\nwhpx_kernel_irqchip = \"Auto\"\nsync_io = \" AUTO \"\n[host]\nqos_boost = \"auto\"\ndata_prefetch = \"AUTO\"\n"+
		"[guest]\nbridge_games = \"Auto\"\nndk_fast_sigsegv = \"auto\"\nndk_direct_chain = \"auto\"\nlaunch_prefetch = \"auto\"\n")
	s, warns := Load(dir, noEnv)
	if len(warns) != 0 {
		t.Fatalf("warnings %q", warns)
	}
	got := s
	got.origins = nil
	if !reflect.DeepEqual(got, Defaults()) {
		t.Fatalf("got %+v, want the recommendation", got)
	}
	if nd := s.Fixed(); len(nd) != 0 {
		t.Errorf("Fixed = %q", nd)
	}
	for _, key := range []string{KeyWHPXKernelIRQChip, KeySyncIO, KeyQoSBoost, KeyDataPrefetch, KeyBridgeGames, KeyNDKFastSigsegv, KeyNDKDirectChain, KeyLaunchPrefetch} {
		if s.Source(key) != Auto {
			t.Errorf("Source(%s) = %v", key, s.Source(key))
		}
	}
	if env := s.EmulatorEnv(true); !reflect.DeepEqual(env, []string{"ANDROID_EMU_WHPX_KERNEL_IRQCHIP=2"}) {
		t.Errorf("EmulatorEnv = %q", env)
	}
	sum := strings.Join(Summary(dir, engine.Classic, noEnv), "\n")
	for _, want := range []string{
		"\nemulator.whpx_kernel_irqchip = auto（交给虚拟化层，Windows 10、11 都交）\n",
		"\nemulator.sync_io = auto（开）\n",
		"\nguest.bridge_games = auto（阴阳师（7 个渠道包）、如鸢国服）\n",
		"\nguest.ndk_fast_sigsegv = auto（明日方舟官服、B 服）\n",
		"\nguest.ndk_direct_chain = auto（明日方舟官服、B 服）\n",
		"\n警告：无",
	} {
		if !strings.Contains(sum, want) {
			t.Errorf("Summary lacks %q:\n%s", want, sum)
		}
	}
	// "auto" is a string: bare it is not TOML, and the whole file is auto with one warning naming the line
	write(t, dir, "[guest]\ndownload_disk = false\nsync_io = auto\n")
	if s, warns := Load(dir, noEnv); !s.DownloadDisk || len(warns) != 1 || !strings.Contains(warns[0], "第 3 行写得不对") {
		t.Errorf("bare auto: %+v %q", s, warns)
	}
}

// What auto stands for is the table's entry: changing it changes every instance that did not pin the switch, and none
// that did.
func TestAutoFollowsTheTable(t *testing.T) {
	k := -1
	for i, o := range options {
		if o.key == KeySyncIO {
			k = i
		}
	}
	saved := options[k].auto
	options[k].auto = "false"
	defer func() { options[k].auto = saved }()
	dir := t.TempDir()
	if s, _ := Load(dir, noEnv); s.SyncIO || s.Source(KeySyncIO) != Auto {
		t.Errorf("no file: %+v", s)
	}
	write(t, dir, "[emulator]\nsync_io = \"auto\"\n")
	if s, _ := Load(dir, noEnv); s.SyncIO {
		t.Errorf("auto: %+v", s)
	}
	if sum := strings.Join(Summary(dir, engine.Classic, noEnv), "\n"); !strings.Contains(sum, "\nemulator.sync_io = auto（关）\n") {
		t.Errorf("Summary:\n%s", sum)
	}
	write(t, dir, "[emulator]\nsync_io = true\n")
	s, _ := Load(dir, noEnv)
	if !s.SyncIO || s.Source(KeySyncIO) != File {
		t.Errorf("pinned true: %+v", s)
	}
	if nd := s.Fixed(); !reflect.DeepEqual(nd, []string{"emulator.sync_io = 固定为 true（modavd.toml 第 2 行）"}) {
		t.Errorf("Fixed = %q", nd)
	}
}

// A variable set to auto (any case, spaces around) is as if unset: the file, then the recommendation, no warning.
func TestAutoInEnv(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[host]\nqos_boost = false\n[guest]\nndk_fast_sigsegv = [\"com.a.b\"]\n")
	env := envOf2(map[string]string{"MODAVD_QOS_BOOST": " Auto ", NDKFastSigsegvEnv: "AUTO", "MODAVD_DL_DISK": "auto"})
	s, warns := Load(dir, env)
	if len(warns) != 0 {
		t.Fatalf("warnings %q", warns)
	}
	if s.QoSBoost || s.Source(KeyQoSBoost) != File || !reflect.DeepEqual(s.NDKFastSigsegv, []string{"com.a.b"}) ||
		s.Source(KeyNDKFastSigsegv) != File || !s.DownloadDisk || s.Source(KeyDownloadDisk) != Auto {
		t.Errorf("got %+v", s)
	}
	if nd := s.Fixed(); !reflect.DeepEqual(nd, []string{
		"host.qos_boost = 固定为 false（modavd.toml 第 2 行）",
		`guest.ndk_fast_sigsegv = 固定为 ["com.a.b"]（modavd.toml 第 4 行）`,
	}) {
		t.Errorf("Fixed = %q", nd)
	}
	// the emulator's own variable is passed on whatever it holds: auto there is the emulator's business
	if s, _ := Load(t.TempDir(), envOf2(map[string]string{IRQChipEnv: "auto"})); s.Source(KeyWHPXKernelIRQChip) != Env ||
		s.EmulatorEnv(true) != nil {
		t.Errorf("%s=auto: %v %q", IRQChipEnv, s.Source(KeyWHPXKernelIRQChip), s.EmulatorEnv(true))
	}
}

func TestParseValues(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "\xef\xbb\xbf# comment\r\n[emulator]\r\nwhpx_kernel_irqchip = \"OFF\"\r\nsync_io = false\r\n"+
		"[host]\nqos_boost = false\ndata_prefetch = false\n[guest]\ndownload_disk = false\nresource_watch = false\ngfx_watchdog_patch = false\nndk_table_patch = false\nlaunch_prefetch = false\nbake_lib_patches = false\n")
	s, warns := Load(dir, noEnv)
	if len(warns) != 0 {
		t.Fatalf("warnings: %q", warns)
	}
	want := Settings{CCDAffinity: "auto", NextKernelSU: "on", NextTranslator: translatorAuto.value, NextInstaller: "stock", NextBalloon: "on", NextMinitouch: "on", NextWiFi: "on", NextControl: "on", NextHostComposer: "on", NextSystemGPUMemory: systemGPUMemoryAuto.value, NextGPUCheck: "on", NextCPUXSave: "on", NextCPUInvariantTSC: "on", NextGPULowLatency: "on", NextWindowGPU: "on", NextTextureCompression: "on", NextRenderMode: "auto", NextGraphicsBackend: "vulkan", NextDNS: "auto", Resolution: "auto", WHPXKernelIRQChip: IRQChipOff, BridgeGames: defaultBridgeGames, NDKFastSigsegv: defaultNoSigsegv, NDKDirectChain: defaultDirectChain}
	s2 := s
	s2.origins = nil
	if !reflect.DeepEqual(s2, want) {
		t.Fatalf("got %+v", s2)
	}
	if got := s.Origin(KeyDownloadDisk); got != "modavd.toml 第 9 行 download_disk = false" {
		t.Errorf("Origin = %q", got)
	}
	if got := s.Origin(KeyWHPXKernelIRQChip); got != `modavd.toml 第 3 行 whpx_kernel_irqchip = "off"` {
		t.Errorf("Origin = %q", got)
	}
	nd := s.Fixed()
	if len(nd) != 10 || nd[0] != `emulator.whpx_kernel_irqchip = 固定为 "off"（modavd.toml 第 3 行）` ||
		nd[3] != "host.data_prefetch = 固定为 false（modavd.toml 第 7 行）" || nd[4] != "guest.download_disk = 固定为 false（modavd.toml 第 9 行）" || nd[6] != "guest.gfx_watchdog_patch = 固定为 false（modavd.toml 第 11 行）" ||
		nd[7] != "guest.ndk_table_patch = 固定为 false（modavd.toml 第 12 行）" ||
		nd[8] != "guest.launch_prefetch = 固定为 false（modavd.toml 第 13 行）" ||
		nd[9] != "guest.bake_lib_patches = 固定为 false（modavd.toml 第 14 行）" {
		t.Errorf("Fixed = %q", nd)
	}
	if env := s.EmulatorEnv(true); !reflect.DeepEqual(env, []string{"ANDROID_EMU_WHPX_KERNEL_IRQCHIP=0"}) {
		t.Errorf("EmulatorEnv = %q", env)
	}
	if env := s.EmulatorEnv(false); env != nil {
		t.Errorf("EmulatorEnv off Windows = %q", env)
	}
}

func TestParseOtherForms(t *testing.T) {
	// dotted keys at the top, an inline table; values that equal the recommendation written out are pinned all the same
	vals, warns := parse([]byte("emulator.whpx_kernel_irqchip = \"on\"\nguest = { download_disk = false, resource_watch = true }\n" +
		"[host]\nqos_boost = true\n"))
	if len(warns) != 0 {
		t.Fatalf("warnings %q", warns)
	}
	s, _ := resolve(vals, noEnv)
	if s.WHPXKernelIRQChip != IRQChipOn || s.DownloadDisk || !s.ResourceWatch || !s.QoSBoost || !s.SyncIO {
		t.Fatalf("got %+v", s)
	}
	if nd := s.Fixed(); !reflect.DeepEqual(nd, []string{
		`emulator.whpx_kernel_irqchip = 固定为 "on"（modavd.toml 第 1 行）`,
		"host.qos_boost = 固定为 true（modavd.toml 第 4 行）",
		"guest.download_disk = 固定为 false（modavd.toml 第 2 行）",
		"guest.resource_watch = 固定为 true（modavd.toml 第 2 行）",
	}) {
		t.Errorf("Fixed = %q", nd)
	}
	if env := s.EmulatorEnv(true); !reflect.DeepEqual(env, []string{"ANDROID_EMU_WHPX_KERNEL_IRQCHIP=2"}) {
		t.Errorf("EmulatorEnv = %q", env)
	}
	// "auto" written out: the same as on, Windows 10 included
	s, _ = resolve(map[string]fileValue{KeyWHPXKernelIRQChip: {value: IRQChipAuto, line: 1, auto: true}}, noEnv)
	if env := s.EmulatorEnv(true); !reflect.DeepEqual(env, []string{"ANDROID_EMU_WHPX_KERNEL_IRQCHIP=2"}) {
		t.Errorf("auto: EmulatorEnv = %q", env)
	}
}

// A broken document is all auto and one warning naming the line; it never fails.
func TestBrokenFileIsAuto(t *testing.T) {
	for name, text := range map[string]string{
		"syntax":          "[guest]\ndownload_disk = false\nresource_watch = \n",
		"no equals":       "[guest]\ndownload_disk false\n",
		"duplicate key":   "[guest]\ndownload_disk = false\ndownload_disk = true\n",
		"duplicate table": "[guest]\ndownload_disk = false\n[guest]\nresource_watch = false\n",
		"bad utf-8":       "[guest]\n# \xff\xfe\ndownload_disk = false\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, text)
			s, warns := Load(dir, noEnv)
			if !s.Unreadable() {
				t.Errorf("Unreadable = false, want true")
			}
			s.origins = nil
			s.unreadable = false
			if !reflect.DeepEqual(s, Defaults()) {
				t.Errorf("got %+v, want auto", s)
			}
			if len(warns) != 1 || !strings.Contains(warns[0], "这次整份按 auto") || !strings.Contains(warns[0], "modavd.toml") {
				t.Errorf("warnings %q", warns)
			}
		})
	}
	// the line is named with the usual fix, not in the decoder's words and without the line itself
	_, warns := parse([]byte("[guest]\ndownload_disk = false\nresource_watch = \n"))
	want := "modavd.toml 第 3 行写得不对（值要写成 true / false，或者用英文双引号括起来的文字，比如 \"auto\"），这次整份按 auto"
	if len(warns) != 1 || warns[0] != want {
		t.Errorf("warnings %q, want %q", warns, want)
	}
	_, warns = parse([]byte("[guest]\ndownload_disk = nope\n"))
	if len(warns) != 1 || !strings.Contains(warns[0], "第 2 行写得不对") || strings.Contains(warns[0], "nope") ||
		strings.Contains(warns[0], "download_disk") || strings.Contains(warns[0], "nan") {
		t.Errorf("warnings %q", warns)
	}
}

// What the person wrote is never in a warning: not the broken line, not an unknown name or table, not a wrong value.
// The warnings reach the manager's log and the problem report.
func TestWarningsDoNotQuoteTheFile(t *testing.T) {
	const secret = "SecretMarker"
	for name, text := range map[string]string{
		"syntax error line":   "[guest]\n" + secret + "_a = = \n",
		"unterminated string": "[guest]\ndownload_disk = \"" + secret + "\n",
		"unknown switch":      "[guest]\n" + secret + "_b = true\n",
		"unknown table":       "[" + secret + "_c]\nsync_io = false\n",
		"unknown table array": "[[" + secret + "_d]]\nsync_io = false\n",
		"unknown dotted":      secret + "_e.sync_io = false\n",
		"wrong string value":  "[emulator]\nwhpx_kernel_irqchip = \"" + secret + "_f\"\n",
		"wrong type":          "[emulator]\nsync_io = \"" + secret + "_g\"\n",
		"array value":         "[emulator]\nsync_io = [\"" + secret + "_h\"]\n",
		"inline table":        "[emulator]\nsync_io = { " + secret + "_i = 1 }\n",
		"comment and switch":  "# " + secret + " in a comment\n[host]\nqos_boost = false # " + secret + "\n" + secret + "_j = 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, text)
			_, warns := Load(dir, noEnv)
			if len(warns) == 0 && name != "comment and switch" {
				t.Fatal("no warning")
			}
			for _, w := range warns {
				if strings.Contains(w, secret) {
					t.Errorf("warning quotes the file: %q", w)
				}
			}
			for _, l := range Summary(dir, engine.Classic, noEnv) {
				if strings.Contains(l, secret) {
					t.Errorf("summary quotes the file: %q", l)
				}
			}
		})
	}
}

// A key with a dot in quotes is one key of that name, not table and switch: only table path + key parts that make
// exactly (known table, known switch) are a switch.
func TestDottedKeysMatchBySegment(t *testing.T) {
	// quoted: one segment holding a dot, under a table or at the top: not a switch, and it must not override the real one
	vals, warns := parse([]byte("[guest]\ndownload_disk = true\n\"guest.download_disk\" = false\n"))
	if !reflect.DeepEqual(vals, map[string]fileValue{KeyDownloadDisk: {value: "true", line: 2}}) {
		t.Errorf("values %v", vals)
	}
	if !reflect.DeepEqual(warns, []string{"modavd.toml 第 3 行有一个不认识的开关，不用它"}) {
		t.Errorf("warnings %q", warns)
	}
	vals, warns = parse([]byte("\"guest.download_disk\" = false\n\"emulator.sync_io\" = false\n"))
	if len(vals) != 0 || len(warns) != 2 {
		t.Errorf("quoted at the top: values %v warnings %q", vals, warns)
	}
	// the dot in quotes between known parts, other ways round
	vals, warns = parse([]byte("[\"guest.more\"]\ndownload_disk = false\n"))
	if len(vals) != 0 || len(warns) != 1 {
		t.Errorf("quoted table: values %v warnings %q", vals, warns)
	}
	vals, warns = parse([]byte("[guest]\n\"download_disk.x\" = false\nguest.download_disk = false\n"))
	if len(vals) != 0 || len(warns) != 2 {
		t.Errorf("deeper path: values %v warnings %q", vals, warns)
	}
	// the two-segment dotted key, bare, at the top: the same key as [guest] download_disk, accepted; quotes round one
	// segment ("guest".download_disk, guest."download_disk") do not change that
	for _, text := range []string{
		"guest.download_disk = false\n",
		"\"guest\".download_disk = false\n",
		"guest.\"download_disk\" = false\n",
		"[guest]\n\"download_disk\" = false\n",
		"[\"guest\"]\ndownload_disk = false\n",
		"guest = { download_disk = false }\n",
		"[guest]\nx = 1\n",
	} {
		vals, warns = parse([]byte(text))
		if text == "[guest]\nx = 1\n" {
			if len(vals) != 0 || len(warns) != 1 {
				t.Errorf("%q: values %v warnings %q", text, vals, warns)
			}
			continue
		}
		if len(warns) != 0 || len(vals) != 1 || vals[KeyDownloadDisk].value != "false" {
			t.Errorf("%q: values %v warnings %q", text, vals, warns)
		}
	}
	// whole load: the dotted key at the top takes effect
	dir := t.TempDir()
	write(t, dir, "guest.download_disk = false\n")
	if s, warns := Load(dir, noEnv); len(warns) != 0 || s.DownloadDisk {
		t.Errorf("Load: %+v %q", s, warns)
	}
}

func TestSummary(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "# private note about Dave\n[emulator]\nwhpx_kernel_irqchip = \"on\"\nsync_io = \"maybe\"\n"+
		"[host]\nqos_boost = false\n[guest]\nresource_watch = false  # why\nmy_secret = 1\nlaunch_prefetch = \"auto\"\n")
	got := strings.Join(Summary(dir, engine.Classic, envOf2(map[string]string{"MODAVD_RES_WATCH": "off", "MODAVD_DL_DISK": "true"})), "\n")
	want := strings.Join([]string{
		"modavd.toml 整理后的内容：每个已识别的开关的有效值和来源，再加上这次读文件的警告。",
		"auto 是跟随这一版 ModAVD 的推荐，括号里是它现在是什么；固定为 … 是用户写死的值。",
		"文件里用户自己写的注释和其它文字不收集；环境变量以生成问题包这一刻的为准。",
		"",
		`emulator.whpx_kernel_irqchip = 固定为 "on"（modavd.toml 第 3 行）`,
		"emulator.sync_io = auto（开）",
		"host.ccd_affinity = auto（沿用开机时的进程调度）",
		"host.qos_boost = 固定为 false（modavd.toml 第 6 行）",
		"host.data_prefetch = auto（开）",
		"guest.download_disk = 固定为 true（环境变量 MODAVD_DL_DISK）",
		"guest.resource_watch = 固定为 false（环境变量 MODAVD_RES_WATCH）",
		"guest.bridge_games = auto（阴阳师（7 个渠道包）、如鸢国服）",
		"guest.ndk_fast_sigsegv = auto（明日方舟官服、B 服）",
		"guest.ndk_direct_chain = auto（明日方舟官服、B 服）",
		"guest.gfx_watchdog_patch = auto（开）",
		"guest.ndk_table_patch = auto（开）",
		"emulator.next_host_composer = auto（开）",
		"emulator.next_system_gpu_memory = auto（" + systemGPUMemoryAuto.name + "）",
		"emulator.next_gpu_check = auto（开）",
		"emulator.next_cpu_xsave = auto（开）",
		"emulator.next_cpu_invariant_tsc = auto（开）",
		"emulator.next_gpu_low_latency = auto（开）",
		"emulator.next_window_gpu = auto（开）",
		"emulator.next_texture_compression = auto（开）",
		"emulator.next_render_mode = auto（跟随 config.ini 的 hw.gpu.mode，新建的实例是 hardware）",
		"emulator.next_graphics_backend = auto（config.ini 里有旧版保存的选择就沿用，没有就是 Vulkan）",
		"emulator.next_dns = auto（开机前检查，优先用电脑自带的 DNS）",
		"emulator.resolution = auto（沿用 config.ini 里的宽高，新建的实例是 1920x1080）",
		"guest.next_kernelsu = auto（开）",
		"guest.next_linker_alias = auto（关）",
		"guest.next_translator = auto（" + translatorAuto.name + "）",
		"guest.next_balloon = auto（开）",
		"guest.next_minitouch = auto（开）",
		"guest.next_wifi = auto（开）",
		"guest.next_control = auto（开）",
		"guest.next_app_root = auto（关）",
		"guest.next_soc_manufacturer = auto（config.ini 里有旧版保存的名称就沿用，没有就是安卓自己的名称）",
		"guest.next_soc_model = auto（config.ini 里有旧版保存的名称就沿用，没有就是安卓自己的名称）",
		"guest.next_gl_vendor = auto（config.ini 里有旧版保存的名称就沿用，没有就是安卓自己的名称）",
		"guest.next_gl_renderer = auto（config.ini 里有旧版保存的名称就沿用，没有就是安卓自己的名称）",
		"guest.next_installer = auto（安卓自带，新建的实例会写成 installerx）",
		"guest.launch_prefetch = auto（开）",
		"guest.bake_lib_patches = auto（开）",
		"guest.captive_portal_https_url = auto（安卓已有地址就不改；Windows 新引擎 Google Play 实例没有地址、默认检测又不通时，改用小米的检测地址）",
		"",
		"警告：",
		`- modavd.toml 第 4 行 emulator.sync_io 的值不认识（只能是 true / false / "auto"），按 auto（开）`,
		"- modavd.toml 第 9 行有一个不认识的开关，不用它",
	}, "\n")
	if got != want {
		t.Errorf("Summary\n%s\nwant\n%s", got, want)
	}
	for _, leak := range []string{"Dave", "why", "my_secret", "maybe", "=off", "=true"} {
		if strings.Contains(got, leak) {
			t.Errorf("Summary has %q", leak)
		}
	}
	// the emulator's own variable: what the file says is not used
	got = strings.Join(Summary(dir, engine.Classic, envOf2(map[string]string{IRQChipEnv: "2"})), "\n")
	if !strings.Contains(got, "emulator.whpx_kernel_irqchip = 由模拟器按环境变量 ANDROID_EMU_WHPX_KERNEL_IRQCHIP 决定\n") {
		t.Errorf("Summary with %s:\n%s", IRQChipEnv, got)
	}
	// no warnings
	dir = t.TempDir()
	write(t, dir, string(Template(engine.Classic)))
	got = strings.Join(Summary(dir, engine.Classic, noEnv), "\n")
	if !strings.HasSuffix(got, "\n\n警告：无") || strings.Contains(got, "= 固定为") {
		t.Errorf("Summary of the template:\n%s", got)
	}
}

// An unknown switch, table or value is left out with a warning naming its line; the rest of the file still counts.
func TestBadEntriesAreSkipped(t *testing.T) {
	text := strings.Join([]string{
		"[emulator]",
		`whpx_kernel_irqchip = "maybe"`, // 2: unknown value
		`sync_io = "off"`,               // 3: a string for a boolean
		"sync_oi = false",               // 4: unknown switch
		"[guest]",
		"download_disk = false", // 6: fine
		"qos_boost = false",     // 7: known name, wrong table
		"[emulater]",            // 8: unknown table
		"sync_io = false",       // 9: under it, not used
		"[[extra]]",             // 10: an array of tables
		"resource_watch = false",
		"[guest.more]", // 12
		"x = 1",
	}, "\n")
	vals, warns := parse([]byte(text))
	if !reflect.DeepEqual(vals, map[string]fileValue{
		KeyWHPXKernelIRQChip: {line: 2, invalid: true},
		KeySyncIO:            {line: 3, invalid: true},
		KeyDownloadDisk:      {value: "false", line: 6},
	}) {
		t.Errorf("values %v", vals)
	}
	want := []string{
		`modavd.toml 第 2 行 emulator.whpx_kernel_irqchip 的值不认识（只能是 "auto" / "on" / "off"），按 auto（交给虚拟化层，Windows 10、11 都交）`,
		`modavd.toml 第 3 行 emulator.sync_io 的值不认识（只能是 true / false / "auto"），按 auto（开）`,
		"modavd.toml 第 4 行有一个不认识的开关，不用它",
		"modavd.toml 第 7 行有一个不认识的开关，不用它（是不是要写在 [host] 下面？）",
		"modavd.toml 第 8 行有一个不认识的段，它下面的开关都不用（认识的段：emulator、host、guest）",
		"modavd.toml 第 10 行有一个不认识的段，它下面的开关都不用（认识的段：emulator、host、guest）",
		"modavd.toml 第 12 行有一个不认识的段，它下面的开关都不用（认识的段：emulator、host、guest）",
	}
	if !reflect.DeepEqual(warns, want) {
		t.Errorf("warnings\n%s\nwant\n%s", strings.Join(warns, "\n"), strings.Join(want, "\n"))
	}
	dir := t.TempDir()
	write(t, dir, text)
	s, _ := Load(dir, noEnv)
	if s.DownloadDisk || !s.SyncIO || !s.QoSBoost || !s.ResourceWatch || !s.LaunchPrefetch || s.WHPXKernelIRQChip != IRQChipAuto {
		t.Errorf("got %+v", s)
	}
}

// A switch written with a value it does not take stays at auto (the file is still readable), but is remembered as
// invalid: a caller about to act on the fallback (revoke app root grants, restart) must be able to tell it from a
// choice. Not written and written false are no fallback.
func TestInvalidValueIsRemembered(t *testing.T) {
	for _, tc := range []struct {
		text    string
		invalid bool
		value   bool
		warns   int
	}{
		{"", false, false, 0},
		{"[guest]\nnext_app_root = false\n", false, false, 0},
		{"[guest]\nnext_app_root = true\n", false, true, 0},
		{"[guest]\nnext_app_root = \"auto\"\n", false, false, 0},
		{"[guest]\nnext_app_root = \"yes\"\n", true, false, 1},
		{"[guest]\nnext_app_root = 1\n", true, false, 1},
	} {
		dir := t.TempDir()
		write(t, dir, tc.text)
		s, warns := Load(dir, noEnv)
		if s.Invalid(KeyNextAppRoot) != tc.invalid || s.NextAppRoot != tc.value || len(warns) != tc.warns {
			t.Errorf("%q: Invalid=%t NextAppRoot=%t warnings=%q", tc.text, s.Invalid(KeyNextAppRoot), s.NextAppRoot, warns)
		}
	}
	// An understood variable wins over the file: then nothing in effect is a fallback.
	dir := t.TempDir()
	write(t, dir, "[guest]\nresource_watch = \"maybe\"\n")
	s, _ := Load(dir, envOf2(map[string]string{"MODAVD_RES_WATCH": "off"}))
	if s.Invalid(KeyResourceWatch) || s.ResourceWatch {
		t.Errorf("env over an invalid file value: %+v", s)
	}
}

// The order: a set environment variable, the file, auto.
func TestPrecedence(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[emulator]\nwhpx_kernel_irqchip = \"on\"\nsync_io = false\n[host]\nqos_boost = false\n[guest]\ndownload_disk = false\n")
	env := map[string]string{
		"MODAVD_SYNC_IO":         "on",   // wins over the file's false
		"MODAVD_QOS_BOOST":       "",     // empty: the file's false
		"MODAVD_RES_WATCH":       " Off", // wins over auto
		"MODAVD_LAUNCH_PREFETCH": "0",    // wins over auto
		IRQChipEnv:               "0",    // inherited by the emulator: the file's "on" is not used
	}
	s, warns := Load(dir, envOf2(env))
	if len(warns) != 0 {
		t.Fatalf("warnings %q", warns)
	}
	if !s.SyncIO || s.QoSBoost || s.DownloadDisk || s.ResourceWatch || s.LaunchPrefetch {
		t.Errorf("got %+v", s)
	}
	for key, want := range map[string]Source{KeySyncIO: Env, KeyQoSBoost: File, KeyDownloadDisk: File, KeyResourceWatch: Env,
		KeyLaunchPrefetch: Env, KeyWHPXKernelIRQChip: Env, KeyGfxWatchdogPatch: Auto} {
		if got := s.Source(key); got != want {
			t.Errorf("Source(%s) = %v, want %v", key, got, want)
		}
	}
	if got := s.Origin(KeyResourceWatch); got != "MODAVD_RES_WATCH= Off" {
		t.Errorf("Origin = %q", got)
	}
	if env := s.EmulatorEnv(true); env != nil {
		t.Errorf("EmulatorEnv with the variable set = %q", env)
	}
	want := []string{
		// the variables are named, not quoted: this line goes to the log and into problem reports
		"emulator.whpx_kernel_irqchip = 由模拟器按环境变量 ANDROID_EMU_WHPX_KERNEL_IRQCHIP 决定",
		// pinned to what auto is now: still pinned
		"emulator.sync_io = 固定为 true（环境变量 MODAVD_SYNC_IO）",
		"host.qos_boost = 固定为 false（modavd.toml 第 5 行）",
		"guest.download_disk = 固定为 false（modavd.toml 第 7 行）",
		"guest.resource_watch = 固定为 false（环境变量 MODAVD_RES_WATCH）",
		"guest.launch_prefetch = 固定为 false（环境变量 MODAVD_LAUNCH_PREFETCH）",
	}
	if nd := s.Fixed(); !reflect.DeepEqual(nd, want) {
		t.Errorf("Fixed\n%q\nwant\n%q", nd, want)
	}
	// without the variables the file counts
	s, _ = Load(dir, noEnv)
	if s.SyncIO || s.WHPXKernelIRQChip != IRQChipOn || !s.ResourceWatch || !s.LaunchPrefetch {
		t.Errorf("file only: %+v", s)
	}
	// without the file the variables still count
	s, _ = Load(t.TempDir(), envOf2(map[string]string{"MODAVD_DL_DISK": "OFF"}))
	if s.DownloadDisk || !s.SyncIO {
		t.Errorf("env only: %+v", s)
	}
}

// The graphics library's watchdog patch (hmfix): auto is on, the file or MODAVD_GFX_WD_PATCH=0 turn it off; the
// variable wins over the file either way, a value it does not understand is not used; pinned off is listed and lands
// in the problem report's summary.
func TestGfxWatchdogPatch(t *testing.T) {
	dir := t.TempDir()
	if s, _ := Load(dir, noEnv); !s.GfxWatchdogPatch || s.Source(KeyGfxWatchdogPatch) != Auto {
		t.Fatalf("auto: %+v", s)
	}
	write(t, dir, "[guest]\ngfx_watchdog_patch = false\n")
	s, warns := Load(dir, noEnv)
	if len(warns) != 0 || s.GfxWatchdogPatch || s.Source(KeyGfxWatchdogPatch) != File {
		t.Fatalf("file: %+v %q", s, warns)
	}
	if nd := s.Fixed(); !reflect.DeepEqual(nd, []string{"guest.gfx_watchdog_patch = 固定为 false（modavd.toml 第 2 行）"}) {
		t.Errorf("Fixed = %q", nd)
	}
	if got := s.Origin(KeyGfxWatchdogPatch); got != "modavd.toml 第 2 行 gfx_watchdog_patch = false" {
		t.Errorf("Origin = %q", got)
	}
	// the variable wins over the file: 1 turns it on, 0 off
	if s, _ := Load(dir, envOf2(map[string]string{"MODAVD_GFX_WD_PATCH": "1"})); !s.GfxWatchdogPatch || s.Source(KeyGfxWatchdogPatch) != Env {
		t.Errorf("variable on over the file's false: %+v", s)
	}
	if s, _ := Load(t.TempDir(), envOf2(map[string]string{"MODAVD_GFX_WD_PATCH": "0"})); s.GfxWatchdogPatch || s.Source(KeyGfxWatchdogPatch) != Env {
		t.Errorf("variable 0: %+v", s)
	}
	// a value it does not understand: not used, the file's false stays, one warning naming the variable
	s, warns = Load(dir, envOf2(map[string]string{"MODAVD_GFX_WD_PATCH": "2"}))
	if s.GfxWatchdogPatch || s.Source(KeyGfxWatchdogPatch) != File || len(warns) != 1 || !strings.Contains(warns[0], "MODAVD_GFX_WD_PATCH") {
		t.Errorf("variable 2: %+v %q", s, warns)
	}
	// written under the wrong table: not used, pointed to [guest]
	write(t, dir, "[host]\ngfx_watchdog_patch = false\n")
	if s, warns := Load(dir, noEnv); !s.GfxWatchdogPatch || len(warns) != 1 || !strings.Contains(warns[0], "[guest]") {
		t.Errorf("wrong table: %+v %q", s, warns)
	}
	write(t, dir, "[guest]\ngfx_watchdog_patch = false\n")
	if got := strings.Join(Summary(dir, engine.Classic, noEnv), "\n"); !strings.Contains(got, "\nguest.gfx_watchdog_patch = 固定为 false（modavd.toml 第 2 行）\n") {
		t.Errorf("Summary:\n%s", got)
	}
}

// The translation table patch: auto is on; the file or MODAVD_NDK_TABLE_PATCH=0 turn it off, 1 in the variable
// turns on what the file turned off, a value it does not understand is not used; pinned off is listed and lands in
// the problem report's summary.
func TestNDKTablePatch(t *testing.T) {
	dir := t.TempDir()
	if s, _ := Load(dir, noEnv); !s.NDKTablePatch || s.Source(KeyNDKTablePatch) != Auto {
		t.Fatalf("auto: %+v", s)
	}
	write(t, dir, "[guest]\nndk_table_patch = false\n")
	s, warns := Load(dir, noEnv)
	if len(warns) != 0 || s.NDKTablePatch || s.Source(KeyNDKTablePatch) != File || !s.GfxWatchdogPatch {
		t.Fatalf("file: %+v %q", s, warns)
	}
	if nd := s.Fixed(); !reflect.DeepEqual(nd, []string{"guest.ndk_table_patch = 固定为 false（modavd.toml 第 2 行）"}) {
		t.Errorf("Fixed = %q", nd)
	}
	if s, _ := Load(dir, envOf2(map[string]string{"MODAVD_NDK_TABLE_PATCH": "1"})); !s.NDKTablePatch || s.Source(KeyNDKTablePatch) != Env {
		t.Errorf("variable 1 over the file's false: %+v", s)
	}
	if s, _ := Load(t.TempDir(), envOf2(map[string]string{"MODAVD_NDK_TABLE_PATCH": "0"})); s.NDKTablePatch || s.Source(KeyNDKTablePatch) != Env {
		t.Errorf("variable 0: %+v", s)
	}
	// a value it does not understand turns nothing off: auto stays, one warning naming the variable
	if s, warns := Load(t.TempDir(), envOf2(map[string]string{"MODAVD_NDK_TABLE_PATCH": "disable"})); !s.NDKTablePatch ||
		s.Source(KeyNDKTablePatch) != Auto || len(warns) != 1 || !strings.Contains(warns[0], "MODAVD_NDK_TABLE_PATCH") {
		t.Errorf("variable disable: %+v %q", s, warns)
	}
	// a string other than "auto" is not a boolean: auto stays, one warning naming the switch
	write(t, dir, "[guest]\nndk_table_patch = \"no\"\n")
	if s, warns := Load(dir, noEnv); !s.NDKTablePatch || len(warns) != 1 || !strings.Contains(warns[0], "guest.ndk_table_patch 的值不认识") {
		t.Errorf("string value: %+v %q", s, warns)
	}
	write(t, dir, "[guest]\nndk_table_patch = false\n")
	if got := strings.Join(Summary(dir, engine.Classic, noEnv), "\n"); !strings.Contains(got, "\nguest.ndk_table_patch = 固定为 false（modavd.toml 第 2 行）\n") {
		t.Errorf("Summary:\n%s", got)
	}
}

func TestUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(Path(dir), 0o755); err != nil { // a folder by that name
		t.Fatal(err)
	}
	s, warns := Load(dir, noEnv)
	if !s.Unreadable() {
		t.Fatal("a file that could not be read is not reported as unreadable")
	}
	s.origins, s.unreadable = nil, false
	if !reflect.DeepEqual(s, Defaults()) || len(warns) != 1 || !strings.Contains(warns[0], "读不了，这次全按 auto") {
		t.Fatalf("got %+v %q", s, warns)
	}
	// A missing file is readable: nothing was written, so "auto" is the person's own state.
	if s, _ := Load(t.TempDir(), noEnv); s.Unreadable() {
		t.Error("a missing file is reported as unreadable")
	}
	// A document that parses as a whole stays readable even when one line is left out: the other switches are used.
	partial := t.TempDir()
	write(t, partial, "[guest]\nno_such_switch = true\n")
	if s, warns := Load(partial, noEnv); s.Unreadable() || len(warns) != 1 {
		t.Errorf("a file with one unknown switch: unreadable = %v, %q", s.Unreadable(), warns)
	}
	// Readable but not parsing as a whole gives no switch at all: like an unreadable file, the defaults are not a choice.
	broken := t.TempDir()
	write(t, broken, "[guest\n")
	if s, warns := Load(broken, noEnv); !s.Unreadable() || len(warns) == 0 {
		t.Errorf("a file with a syntax error: unreadable = %v, %q", s.Unreadable(), warns)
	}
}

func TestEnsureTemplate(t *testing.T) {
	dir := t.TempDir()
	created, err := EnsureTemplate(dir, engine.Classic)
	if err != nil || !created {
		t.Fatalf("EnsureTemplate = %v, %v", created, err)
	}
	b, err := os.ReadFile(Path(dir))
	if err != nil || string(b) != string(Template(engine.Classic)) {
		t.Fatalf("written %q, %v", b, err)
	}
	// an existing file is never replaced, whatever it holds (an empty one included)
	for _, text := range []string{"[guest]\ndownload_disk = false\n", "", "not toml at all ["} {
		write(t, dir, text)
		created, err := EnsureTemplate(dir, engine.Classic)
		if err != nil || created {
			t.Fatalf("EnsureTemplate over %q = %v, %v", text, created, err)
		}
		if b, _ := os.ReadFile(Path(dir)); string(b) != text {
			t.Fatalf("file replaced: %q", b)
		}
	}
	// a folder that is not there: an error, no panic
	if _, err := EnsureTemplate(filepath.Join(dir, "missing"), engine.Classic); err == nil {
		t.Fatal("no error for a missing folder")
	}
}

// An older file keeps every byte the person wrote, and the switches this version's template has that it does not
// mention are added at the end as the template writes them, commented out (ModAVD/ModAVD#572). A second call adds
// nothing, and what the file parses to is the same before and after.
func TestCompleteAddsMissingSwitches(t *testing.T) {
	dir := t.TempDir()
	// an older template: every switch but data_prefetch and bake_lib_patches, with the person's own pins and comment
	var b strings.Builder
	b.WriteString("# 我自己的注释\n")
	for _, sec := range sections {
		fmt.Fprintf(&b, "\n[%s]\n", sec)
		for _, o := range options {
			if o.section() != sec || !inTemplate(o, engine.Classic) || o.key == KeyDataPrefetch || o.key == KeyBakeLibPatches {
				continue
			}
			switch o.key {
			case KeyWHPXKernelIRQChip:
				b.WriteString("whpx_kernel_irqchip = \"off\"\n")
			case KeyQoSBoost:
				b.WriteString("qos_boost = false\n")
			case KeyBridgeGames:
				b.WriteString("# 游戏名单\nbridge_games = [\"com.a.b\"]\n")
			case KeyResourceWatch:
				b.WriteString("resource_watch = false\n")
			default:
				fmt.Fprintf(&b, "# %s = \"auto\"\n", o.name())
			}
		}
	}
	old := b.String()
	write(t, dir, old)
	before, warns := Load(dir, noEnv)
	if len(warns) != 0 {
		t.Fatalf("warnings of the old file: %q", warns)
	}
	added, err := Complete(dir, engine.Classic)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{KeyDataPrefetch, KeyBakeLibPatches}; !reflect.DeepEqual(added, want) {
		t.Fatalf("added = %q, want %q", added, want)
	}
	after := readFile(t, dir)
	if !keepsLines(after, old) {
		t.Fatalf("the old lines changed:\n%s", after)
	}
	for _, want := range []string{
		"\n# auto 现在是：开。想固定就写 true 或 false。\n# auto is now: on. To pin it, write true or false.\n# data_prefetch = \"auto\"\n",
		"\n# bake_lib_patches = \"auto\"\n",
	} {
		if !strings.Contains(after, want) {
			t.Errorf("after lacks %q:\n%s", want, after)
		}
	}
	// the added comments move the lines of what follows: every switch's value stays the same
	got, warns := Load(dir, noEnv)
	got.origins, before.origins = nil, nil
	if len(warns) != 0 || !reflect.DeepEqual(got, before) {
		t.Fatalf("parse changed: %+v %q, before %+v", got, warns, before)
	}
	// once is enough: a switch mentioned, commented out included, is never added again
	added, err = Complete(dir, engine.Classic)
	if err != nil || len(added) != 0 {
		t.Fatalf("second Complete = %q, %v", added, err)
	}
	if again := readFile(t, dir); again != after {
		t.Fatalf("second Complete changed the file:\n%s", again)
	}
	if n := strings.Count(after, "# data_prefetch = \"auto\""); n != 1 {
		t.Errorf("data_prefetch written %d times", n)
	}
}

// A switch missing from a table that is not the last one is added at the end of that table, before the next header:
// uncommented, it belongs to its own table (ModAVD/ModAVD#572).
func TestCompleteInsertsAtTheEndOfItsSection(t *testing.T) {
	dir := t.TempDir()
	// an old file with [host] first and [guest] after it, missing one [host] switch
	var b strings.Builder
	for _, sec := range sections {
		fmt.Fprintf(&b, "[%s]\n", sec)
		for _, o := range options {
			if o.section() != sec || !inTemplate(o, engine.Classic) || (sec == "host" && o.key == KeyDataPrefetch) {
				continue
			}
			fmt.Fprintf(&b, "# %s = \"auto\"\n", o.name())
		}
		b.WriteString("\n")
	}
	old := b.String()
	write(t, dir, old)
	added, err := Complete(dir, engine.Classic)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{KeyDataPrefetch}; !reflect.DeepEqual(added, want) {
		t.Fatalf("added = %q, want %q", added, want)
	}
	after := readFile(t, dir)
	if !keepsLines(after, old) {
		t.Fatalf("the old lines changed:\n%s", after)
	}
	line, guest := strings.Index(after, "# data_prefetch = \"auto\""), strings.Index(after, "[guest]")
	if line < 0 || guest < 0 || line > guest {
		t.Fatalf("data_prefetch not at the end of [host]:\n%s", after)
	}
	// uncommented it belongs to [host]: false is read for it, with no warning about the table
	write(t, dir, strings.Replace(after, "# data_prefetch = \"auto\"", "data_prefetch = false", 1))
	got, warns := Load(dir, noEnv)
	if len(warns) != 0 || got.DataPrefetch {
		t.Fatalf("uncommented: %+v, %q", got, warns)
	}
}

// A table the file has not got at all comes with its header, once: the switches are appended under it.
func TestCompleteAddsMissingSection(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("[guest]\n")
	for _, o := range options {
		if o.section() == "guest" && inTemplate(o, engine.Classic) {
			fmt.Fprintf(&b, "# %s = \"auto\"\n", o.name())
		}
	}
	write(t, dir, b.String())
	added, err := Complete(dir, engine.Classic)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(added, KeyDataPrefetch) || slices.Contains(added, KeyDownloadDisk) {
		t.Fatalf("added = %q", added)
	}
	after := readFile(t, dir)
	if strings.Count(after, "[guest]") != 1 || strings.Count(after, "[host]") != 1 || strings.Count(after, "[emulator]") != 1 {
		t.Errorf("section headers:\n%s", after)
	}
	if !strings.Contains(after, "\n[host]\n\n# 不让 Windows") || !strings.Contains(after, "\n# data_prefetch = \"auto\"\n") {
		t.Errorf("the [host] block is not together:\n%s", after)
	}
}

// A table header in another spelling (a quoted one) is still that table: the additions go under it, not a second
// [guest] at the end of the file.
func TestCompleteUnderstandsAQuotedHeader(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[\"guest\"]\ndownload_disk = false\n")
	added, err := Complete(dir, engine.Classic)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(added, KeyResourceWatch) {
		t.Fatalf("added = %q", added)
	}
	after := readFile(t, dir)
	if strings.Count(after, "guest") < 1 || strings.Count(after, "[guest]") != 0 {
		t.Fatalf("a second [guest] table was written:\n%s", after)
	}
	if got, warns := Load(dir, noEnv); len(warns) != 0 || got.DownloadDisk {
		t.Fatalf("got %+v, %q", got, warns)
	}
}

func TestLayoutNoticeOncePerRevision(t *testing.T) {
	dir := t.TempDir()
	for _, text := range []string{
		"guest = { download_disk = false }\n",
		"\ufeff\"guest\".download_disk = false\r\n",
		"# a private note\nguest.download_disk = false\n",
	} {
		write(t, dir, text)
		added, err := Complete(dir, engine.Classic)
		if len(added) != 0 || err == nil || !strings.Contains(err.Error(), "当前设置文件的格式不支持自动补充说明") || strings.Contains(err.Error(), "private") {
			t.Fatalf("first notice: %q, %v", added, err)
		}
		write(t, dir, text) // identical content, even after another save
		if added, err := Complete(dir, engine.Classic); len(added) != 0 || err != nil {
			t.Fatalf("repeated notice: %q, %v", added, err)
		}
		if got := readFile(t, dir); got != text {
			t.Fatalf("changed file: %q", got)
		}
		if s, warnings := Load(dir, noEnv); s.DownloadDisk || len(warnings) != 0 {
			t.Fatalf("settings changed: %+v, %q", s, warnings)
		}
	}
	// A quoted key with a dot is not a dotted key. An inline table
	// belonging to someone else does not prevent normal completion.
	write(t, dir, "\"guest.download_disk\" = true\nextra = { x = 1 }\n[guest]\ndownload_disk = false\n")
	if added, err := Complete(dir, engine.Classic); err != nil || len(added) == 0 {
		t.Fatalf("ordinary sections: %q, %v", added, err)
	}
}

func TestCompletionKeepsCRLF(t *testing.T) {
	dir := t.TempDir()
	text := "\ufeff[emulator]\r\nsync_io = false\r\n\r\n[guest]\r\ndownload_disk = false"
	write(t, dir, text)
	if added, err := Complete(dir, engine.Classic); err != nil || len(added) == 0 {
		t.Fatalf("completion: %q, %v", added, err)
	}
	got := readFile(t, dir)
	if strings.ContainsAny(strings.ReplaceAll(got, "\r\n", ""), "\r\n") || !strings.HasPrefix(got, "\ufeff[emulator]\r\nsync_io = false\r\n") ||
		!strings.Contains(got, "\r\n[host]\r\n") || !strings.Contains(got, "[guest]\r\ndownload_disk = false\r\n") {
		t.Fatalf("line endings: %q", got)
	}
	if added, err := Complete(dir, engine.Classic); err != nil || len(added) != 0 || readFile(t, dir) != got {
		t.Fatalf("second completion: %q, %v", added, err)
	}
}

func TestCompletionCleansOnlyOwnTemps(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[guest]\n")
	tmp, err := os.CreateTemp(dir, FileName+".modavd-*.tmp")
	if err != nil {
		t.Fatal(err)
	}
	if err := tmp.Close(); err != nil {
		t.Fatal(err)
	}
	keep := []string{"other.tmp", "modavd.toml.tmp", "modavd.toml.modavd-backup.tmp",
		"modavd.toml.modavd-123.tmp.bak", "modavd.toml.modavd-0001.tmp", "modavd.toml.modavd-4294967296.tmp"}
	for _, name := range keep {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "modavd.toml.modavd-22.tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	keep = append(keep, "modavd.toml.modavd-22.tmp")
	if err := os.Link(filepath.Join(dir, keep[0]), filepath.Join(dir, "modavd.toml.modavd-23.tmp")); err == nil {
		keep = append(keep, "modavd.toml.modavd-23.tmp")
	}
	if _, err := Complete(dir, engine.Classic); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(tmp.Name()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old temp still present: %v", err)
	}
	for _, name := range keep {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("removed %s: %v", name, err)
		}
	}
}

func TestListLogsDistinguishFalseFromEmpty(t *testing.T) {
	dir := t.TempDir()
	for _, spelling := range []string{"false", "[]"} {
		write(t, dir, "[guest]\nndk_direct_chain = "+spelling+"\n")
		s, warnings := Load(dir, noEnv)
		want := "固定为 " + spelling + "（modavd.toml 第 2 行）"
		line := KeyNDKDirectChain + " = " + want
		if len(warnings) != 0 || s.NDKDirectChain != nil ||
			s.Origin(KeyNDKDirectChain) != "modavd.toml 第 2 行 ndk_direct_chain = "+spelling ||
			s.Describe(KeyNDKDirectChain) != want || !slices.Contains(s.Fixed(), line) || !slices.Contains(Summary(dir, engine.Classic, noEnv), line) {
			t.Fatalf("%s: %+v, %q, %q", spelling, s, s.Fixed(), warnings)
		}
	}
}

// A file where appending the missing sections would define a table twice (guest.download_disk at the top level
// already makes guest) is left alone, with an explanation on the first attempt.
func TestCompleteRefusesAChange(t *testing.T) {
	dir := t.TempDir()
	text := "guest.download_disk = false\n"
	write(t, dir, text)
	if _, err := Complete(dir, engine.Classic); err == nil {
		t.Fatal("want an error")
	}
	if got := readFile(t, dir); got != text {
		t.Fatalf("file changed:\n%s", got)
	}
	// not TOML at all: nothing is added (Load already warns about it)
	text = "[guest\ndownload_disk = false\n"
	write(t, dir, text)
	if added, err := Complete(dir, engine.Classic); err != nil || len(added) != 0 {
		t.Fatalf("broken file: %q, %v", added, err)
	}
	if got := readFile(t, dir); got != text {
		t.Fatalf("broken file changed:\n%s", got)
	}
}

// A [ inside a multi-line string is not a table header: the additions for that table go after the string, and the
// string reads the same as before.
func TestCompleteIgnoresBracketsInStrings(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[guest]\ndownload_disk = false\nnote = \"\"\"\n[host]\n\"\"\"\n")
	added, err := Complete(dir, engine.Classic)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(added, KeyDownloadDisk) || !slices.Contains(added, KeyResourceWatch) {
		t.Fatalf("added = %q", added)
	}
	after := readFile(t, dir)
	if !strings.Contains(after, "note = \"\"\"\n[host]\n\"\"\"\n") {
		t.Fatalf("something was written into the string:\n%s", after)
	}
	if i, j := strings.Index(after, "# resource_watch = \"auto\""), strings.Index(after, "[host]\n\"\"\""); i < 0 || j < 0 || i < j {
		t.Fatalf("the [guest] additions are not after the string:\n%s", after)
	}
}

// A last line without a newline is closed before the first added comment, and a second call adds nothing: the file's
// line is kept whole (ModAVD/ModAVD#572).
func TestCompleteWithoutTrailingNewline(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[guest]\n\n# download_disk = false")
	if _, err := Complete(dir, engine.Classic); err != nil {
		t.Fatal(err)
	}
	after := readFile(t, dir)
	if !strings.HasPrefix(after, "[guest]\n\n# download_disk = false\n") {
		t.Fatalf("the last line was not closed first:\n%s", after)
	}
	added, err := Complete(dir, engine.Classic)
	if err != nil || len(added) != 0 {
		t.Fatalf("second Complete = %q, %v", added, err)
	}
	if again := readFile(t, dir); again != after {
		t.Fatalf("second Complete changed the file:\n%s", again)
	}
}

// A UTF-8 BOM (Notepad may write one) does not move the additions into the first table.
func TestCompleteWithBOM(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "\xef\xbb\xbf[guest]\r\n# download_disk = false\r\n[host]\r\n# data_prefetch = \"auto\"\r\n")
	if _, err := Complete(dir, engine.Classic); err != nil {
		t.Fatal(err)
	}
	after := readFile(t, dir)
	if !strings.HasPrefix(after, "\xef\xbb\xbf[guest]\r\n") {
		t.Fatalf("the BOM or the first line moved:\n%q", after)
	}
	if i, j := strings.Index(after, "# resource_watch = \"auto\""), strings.Index(after, "[host]"); i < 0 || j < 0 || i > j {
		t.Fatalf("the [guest] additions are not before [host]:\n%q", after)
	}
}

// A modavd.toml shared with other instances through a symbolic link is read as it is but never completed: the atomic
// replace would turn the link into a copy of its own, and later edits of the shared file would not reach this
// instance (ModAVD/ModAVD#572).
func TestCompleteLeavesASymlinkAlone(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(t.TempDir(), "shared.toml")
	text := "[guest]\n"
	if err := os.WriteFile(shared, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, Path(dir)); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	added, err := Complete(dir, engine.Classic)
	if err != nil || len(added) != 0 {
		t.Fatalf("Complete = %q, %v", added, err)
	}
	if b, err := os.ReadFile(shared); err != nil || string(b) != text {
		t.Fatalf("the shared file changed: %q, %v", b, err)
	}
	if st, err := os.Lstat(Path(dir)); err != nil || st.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("the link was replaced: %v, %v", st, err)
	}
	// reading is unchanged: the link is followed as before
	if got, warns := Load(dir, noEnv); len(warns) != 0 || !got.DownloadDisk {
		t.Fatalf("Load = %+v, %q", got, warns)
	}
}

// A hard link is another name of the same file: completing it would leave the other name on the old content.
func TestCompleteLeavesAHardLinkAlone(t *testing.T) {
	dir := t.TempDir()
	text := "[guest]\n"
	write(t, dir, text)
	other := Path(dir) + ".other"
	if err := os.Link(Path(dir), other); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	added, err := Complete(dir, engine.Classic)
	if err != nil || len(added) != 0 {
		t.Fatalf("Complete = %q, %v", added, err)
	}
	for _, p := range []string{Path(dir), other} {
		if b, err := os.ReadFile(p); err != nil || string(b) != text {
			t.Fatalf("%s changed: %q, %v", p, b, err)
		}
	}
}

// A hard link made between reading the file and writing the additions: the other name would keep the old content,
// so the save is skipped like one made meanwhile.
func TestReplaceFileKeepsAHardLink(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[guest]\n")
	old, info, err := currentFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	other := Path(dir) + ".other"
	if err := os.Link(Path(dir), other); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	if err := replaceFile(Path(dir), append(slices.Clone(old), "# new\n"...), old, info); !errors.Is(err, errFileChanged) {
		t.Fatalf("replaceFile = %v, want errFileChanged", err)
	}
	for _, p := range []string{Path(dir), other} {
		if b, _ := os.ReadFile(p); string(b) != "[guest]\n" {
			t.Fatalf("%s changed: %q", p, b)
		}
	}
}

// A save between reading the file and writing the additions is kept: the additions are skipped (the next start does
// them) instead of going back over the newer file with the old content.
func TestReplaceFileKeepsAFileSavedMeanwhile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[guest]\n")
	old, info, err := currentFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	// the same file, saved with other content
	write(t, dir, "[guest]\ndownload_disk = false\n")
	if err := replaceFile(Path(dir), append(slices.Clone(old), "# new\n"...), old, info); !errors.Is(err, errFileChanged) {
		t.Fatalf("replaceFile = %v, want errFileChanged", err)
	}
	if got := readFile(t, dir); got != "[guest]\ndownload_disk = false\n" {
		t.Fatalf("the save was overwritten:\n%s", got)
	}
	// another file with the same content: the identity changed too
	old, info, err = currentFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	tmp := Path(dir) + ".other"
	if err := os.WriteFile(tmp, old, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, Path(dir)); err != nil {
		t.Fatal(err)
	}
	if err := replaceFile(Path(dir), append(slices.Clone(old), "# new\n"...), old, info); !errors.Is(err, errFileChanged) {
		t.Fatalf("replaceFile over another file = %v, want errFileChanged", err)
	}
	// nothing changed meanwhile: it is replaced
	old, info, err = currentFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := replaceFile(Path(dir), append(slices.Clone(old), "# new\n"...), old, info); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir); !strings.HasSuffix(got, "# new\n") {
		t.Fatalf("not replaced:\n%s", got)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) != 0 {
		t.Fatalf("temporary file left behind: %q", left)
	}
}

// keepsLines: every non-empty line of old is in got, in the same order (got may have new lines in between).
func keepsLines(got, old string) bool {
	var want []string
	for _, line := range strings.Split(old, "\n") {
		if line != "" {
			want = append(want, line)
		}
	}
	i := 0
	for _, line := range strings.Split(got, "\n") {
		if i < len(want) && line == want[i] {
			i++
		}
	}
	return i == len(want)
}

func readFile(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// An older file keeps working: what it pinned stays pinned, the template of an earlier version (every switch commented
// out at the value it had then) is all auto.
func TestOlderFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "# ModAVD 实例设置。删掉这个文件等于全部用默认值\n[emulator]\n# sync_io = true\nwhpx_kernel_irqchip = \"auto\"\n"+
		"[guest]\n# download_disk = true\nndk_fast_sigsegv = [\"com.hypergryph.arknights\", \"com.hypergryph.arknights.bilibili\"]\nresource_watch = false\n")
	s, warns := Load(dir, noEnv)
	if len(warns) != 0 || s.ResourceWatch || !s.SyncIO || !s.DownloadDisk || !reflect.DeepEqual(s.NDKFastSigsegv, defaultNoSigsegv) {
		t.Fatalf("got %+v %q", s, warns)
	}
	if nd := s.Fixed(); !reflect.DeepEqual(nd, []string{
		"guest.resource_watch = 固定为 false（modavd.toml 第 8 行）",
		`guest.ndk_fast_sigsegv = 固定为 ["com.hypergryph.arknights", "com.hypergryph.arknights.bilibili"]（modavd.toml 第 7 行）`,
	}) {
		t.Errorf("Fixed = %q", nd)
	}
}

// A switch's variable: 1 / true / on / yes turn it on, 0 / false / off / no off (any case, spaces around); any other
// value is not used (the file, then auto) and is one warning that does not repeat the value.
func TestEnvSwitchValues(t *testing.T) {
	const warning = "环境变量 MODAVD_QOS_BOOST 的值不认识，这次没用它：写 1 打开、0 关闭、auto 跟随推荐"
	// qos_boost is auto (on); the file below turns it off
	const fileFalse = "[host]\nqos_boost = false\n"
	for _, c := range []struct {
		env  string
		file string
		want bool
	}{
		{"1", "", true}, {"true", "", true}, {"on", "", true}, {"yes", "", true}, {" 1 ", "", true}, {"TRUE", "", true},
		{"0", "", false}, {"false", "", false}, {"off", "", false}, {"no", "", false}, {" 0 ", "", false},
		{"On", fileFalse, true}, {"1", fileFalse, true}, {"0", fileFalse, false},
	} {
		dir := t.TempDir()
		if c.file != "" {
			write(t, dir, c.file)
		}
		s, warns := Load(dir, envOf2(map[string]string{"MODAVD_QOS_BOOST": c.env}))
		if s.QoSBoost != c.want || s.Source(KeyQoSBoost) != Env || len(warns) != 0 {
			t.Errorf("env %q file %q: QoSBoost %v source %v warnings %q, want %v from Env", c.env, c.file, s.QoSBoost,
				s.Source(KeyQoSBoost), warns, c.want)
		}
		if got := s.Origin(KeyQoSBoost); got != "MODAVD_QOS_BOOST="+c.env {
			t.Errorf("env %q: Origin = %q", c.env, got)
		}
	}
	for _, bad := range []string{"2", "enable", " maybe "} {
		// not in the file: auto
		s, warns := Load(t.TempDir(), envOf2(map[string]string{"MODAVD_QOS_BOOST": bad}))
		if !s.QoSBoost || s.Source(KeyQoSBoost) != Auto || !reflect.DeepEqual(warns, []string{warning}) {
			t.Errorf("env %q, no file: %v %v %q", bad, s.QoSBoost, s.Source(KeyQoSBoost), warns)
		}
		// in the file: the file
		dir := t.TempDir()
		write(t, dir, fileFalse)
		s, warns = Load(dir, envOf2(map[string]string{"MODAVD_QOS_BOOST": bad}))
		if s.QoSBoost || s.Source(KeyQoSBoost) != File || !reflect.DeepEqual(warns, []string{warning}) {
			t.Errorf("env %q, file false: %v %v %q", bad, s.QoSBoost, s.Source(KeyQoSBoost), warns)
		}
		if strings.Contains(strings.Join(warns, "\n"), strings.TrimSpace(bad)) {
			t.Errorf("warning repeats the value %q: %q", bad, warns)
		}
		// the summary carries the warning too
		if sum := strings.Join(Summary(dir, engine.Classic, envOf2(map[string]string{"MODAVD_QOS_BOOST": bad})), "\n"); !strings.Contains(sum, "- "+warning) {
			t.Errorf("Summary lacks the warning:\n%s", sum)
		}
	}
	// empty is not set: no warning
	if _, warns := Load(t.TempDir(), envOf2(map[string]string{"MODAVD_QOS_BOOST": ""})); len(warns) != 0 {
		t.Errorf("empty variable: warnings %q", warns)
	}
}

// defaultNoSigsegv is what ndk_fast_sigsegv's auto stands for: Arknights, official and Bilibili servers.
var defaultNoSigsegv = []string{"com.hypergryph.arknights", "com.hypergryph.arknights.bilibili"}

// defaultDirectChain is what ndk_direct_chain's auto stands for: Arknights, official and Bilibili servers.
var defaultDirectChain = []string{"com.hypergryph.arknights", "com.hypergryph.arknights.bilibili"}

// ndk_fast_sigsegv (ModAVD/ModAVD#488): auto is Arknights; an array of package names in the file replaces that and
// pins it, each kept once in the order written; an empty array is none; anything else is that line not used (auto
// applies), with a warning that does not quote it.
func TestPackageListInFile(t *testing.T) {
	// no file, or the template: the auto list, not pinned
	if s, warns := Load(t.TempDir(), noEnv); len(warns) != 0 || !reflect.DeepEqual(s.NDKFastSigsegv, defaultNoSigsegv) ||
		len(s.Fixed()) != 0 || s.Source(KeyNDKFastSigsegv) != Auto {
		t.Fatalf("no file: %q %q %q", s.NDKFastSigsegv, warns, s.Fixed())
	}
	if !strings.Contains(string(Template(engine.Classic)), "\n# ndk_fast_sigsegv = \"auto\"\n") {
		t.Errorf("template:\n%s", Template(engine.Classic))
	}
	dir := t.TempDir()
	write(t, dir, "[guest]\nndk_fast_sigsegv = [\"com.hypergryph.arknights\", \"com.example.Game_2\", \"com.hypergryph.arknights\"]\n")
	s, warns := Load(dir, noEnv)
	if len(warns) != 0 || !reflect.DeepEqual(s.NDKFastSigsegv, []string{"com.hypergryph.arknights", "com.example.Game_2"}) {
		t.Fatalf("got %q %q", s.NDKFastSigsegv, warns)
	}
	if got := s.Origin(KeyNDKFastSigsegv); got != `modavd.toml 第 2 行 ndk_fast_sigsegv = ["com.hypergryph.arknights", "com.example.Game_2"]` {
		t.Errorf("Origin = %q", got)
	}
	if nd := s.Fixed(); !reflect.DeepEqual(nd, []string{
		`guest.ndk_fast_sigsegv = 固定为 ["com.hypergryph.arknights", "com.example.Game_2"]（modavd.toml 第 2 行）`}) {
		t.Errorf("Fixed = %q", nd)
	}
	// written out empty, multi-line with a trailing comma, as a dotted key
	for text, want := range map[string][]string{
		"[guest]\nndk_fast_sigsegv = []\n":                                   nil,
		"[guest]\nndk_fast_sigsegv = [\n  \"com.a.b\",\n  \"org.c.d\",\n]\n": {"com.a.b", "org.c.d"},
		"guest.ndk_fast_sigsegv = [\"com.a.b\"]\n":                           {"com.a.b"},
	} {
		write(t, dir, text)
		s, warns := Load(dir, noEnv)
		if len(warns) != 0 || !reflect.DeepEqual(s.NDKFastSigsegv, want) {
			t.Errorf("%q: got %q %q", text, s.NDKFastSigsegv, warns)
		}
	}
	// turned off: the empty list is pinned and says so
	write(t, dir, "[guest]\nndk_fast_sigsegv = []\n")
	s, _ = Load(dir, noEnv)
	if nd := s.Fixed(); !reflect.DeepEqual(nd, []string{"guest.ndk_fast_sigsegv = 固定为 []（modavd.toml 第 2 行）"}) {
		t.Errorf("Fixed of [] = %q", nd)
	}
	// the auto list written out is the same list, but pinned: a later version's recommendation does not reach it
	write(t, dir, "[guest]\nndk_fast_sigsegv = [\"com.hypergryph.arknights\", \"com.hypergryph.arknights.bilibili\"]\n")
	if s, warns := Load(dir, noEnv); len(warns) != 0 || !reflect.DeepEqual(s.NDKFastSigsegv, defaultNoSigsegv) ||
		s.Source(KeyNDKFastSigsegv) != File || len(s.Fixed()) != 1 {
		t.Errorf("the auto list written out: %q %q %q", s.NDKFastSigsegv, warns, s.Fixed())
	}
	const secret = "SecretMarker"
	for name, text := range map[string]string{
		"a string":        "[guest]\nndk_fast_sigsegv = \"com.a." + secret + "\"\n",
		"a number in it":  "[guest]\nndk_fast_sigsegv = [\"com.a.b\", 1]\n",
		"one part":        "[guest]\nndk_fast_sigsegv = [\"com.a.b\", \"" + secret + "\"]\n",
		"a space":         "[guest]\nndk_fast_sigsegv = [\"com.a.b \"]\n",
		"a shell char":    "[guest]\nndk_fast_sigsegv = [\"com.a;" + secret + ".b\"]\n",
		"a digit first":   "[guest]\nndk_fast_sigsegv = [\"com.1" + secret + ".b\"]\n",
		"an empty part":   "[guest]\nndk_fast_sigsegv = [\"com..b\"]\n",
		"an empty name":   "[guest]\nndk_fast_sigsegv = [\"\"]\n",
		"too long":        "[guest]\nndk_fast_sigsegv = [\"com." + strings.Repeat("a", MaxPackageLen) + "\"]\n",
		"a nested array":  "[guest]\nndk_fast_sigsegv = [[\"com.a.b\"]]\n",
		"an inline table": "[guest]\nndk_fast_sigsegv = [{ x = \"com.a.b\" }]\n",
		"auto in a list":  "[guest]\nndk_fast_sigsegv = [\"auto\"]\n",
	} {
		write(t, dir, text)
		s, warns := Load(dir, noEnv)
		want := `modavd.toml 第 2 行 guest.ndk_fast_sigsegv 的值不认识（只能是 "auto" 或 true（跟随推荐），false（关掉，等于 []），或者英文双引号括起来的包名列表，比如 ["com.hypergryph.arknights"]），` +
			`按 auto（明日方舟官服、B 服）`
		if !reflect.DeepEqual(s.NDKFastSigsegv, defaultNoSigsegv) || !reflect.DeepEqual(warns, []string{want}) {
			t.Errorf("%s: got %q %q", name, s.NDKFastSigsegv, warns)
		}
		for _, l := range Summary(dir, engine.Classic, noEnv) {
			if strings.Contains(l, secret) {
				t.Errorf("%s: summary quotes the file: %q", name, l)
			}
		}
	}
	// a boolean is read as for a boolean switch (ModAVD/ModAVD#572): false is off, the same as [], and true is the
	// recommendation, the same as "auto": neither is a warning
	write(t, dir, "[guest]\nndk_fast_sigsegv = false\n")
	s, warns = Load(dir, noEnv)
	if len(warns) != 0 || s.NDKFastSigsegv != nil || s.Source(KeyNDKFastSigsegv) != File ||
		s.Describe(KeyNDKFastSigsegv) != "固定为 false（modavd.toml 第 2 行）" {
		t.Errorf("false: %q %v %q %q", s.NDKFastSigsegv, s.Source(KeyNDKFastSigsegv), warns, s.Describe(KeyNDKFastSigsegv))
	}
	write(t, dir, "[guest]\nndk_fast_sigsegv = true\n")
	s, warns = Load(dir, noEnv)
	if len(warns) != 0 || !reflect.DeepEqual(s.NDKFastSigsegv, defaultNoSigsegv) || s.Source(KeyNDKFastSigsegv) != Auto {
		t.Errorf("true: %q %v %q", s.NDKFastSigsegv, s.Source(KeyNDKFastSigsegv), warns)
	}
}

func TestValidPackage(t *testing.T) {
	for _, ok := range []string{"com.hypergryph.arknights", "a.b", "com.netease.onmyoji.mi", "Com.Ex_1.A9", "a." + strings.Repeat("b", MaxPackageLen-2)} {
		if !ValidPackage(ok) {
			t.Errorf("ValidPackage(%q) = false", ok)
		}
	}
	for _, bad := range []string{"", "com", ".a.b", "a.b.", "a..b", "1a.b", "a.1b", "_a.b", "a.b-c", "a.b c", "a/b.c", "a.b;c",
		"a.b'c", "a.b$c", "a.\u00e9", "a." + strings.Repeat("b", MaxPackageLen-1)} {
		if ValidPackage(bad) {
			t.Errorf("ValidPackage(%q) = true", bad)
		}
	}
}

// MODAVD_NDK_FAST_SIGSEGV: package names separated by commas, 0 for none, auto as if unset; it wins over the file.
// Anything else is not used, with a warning that does not repeat it.
func TestPackageListEnv(t *testing.T) {
	const warning = "环境变量 MODAVD_NDK_FAST_SIGSEGV 的值不认识，这次没用它：写英文逗号隔开的包名，写 0 表示一个都不要，写 auto 跟随推荐"
	dir := t.TempDir()
	write(t, dir, "[guest]\nndk_fast_sigsegv = [\"com.a.b\"]\n")
	for v, want := range map[string][]string{
		"com.c.d":                       {"com.c.d"},
		" com.c.d , org.e.f,,com.c.d ,": {"com.c.d", "org.e.f"},
		"0":                             nil,
		" 0 ":                           nil,
	} {
		s, warns := Load(dir, envOf2(map[string]string{NDKFastSigsegvEnv: v}))
		if len(warns) != 0 || !reflect.DeepEqual(s.NDKFastSigsegv, want) || s.Source(KeyNDKFastSigsegv) != Env {
			t.Errorf("%q: got %q %v %q", v, s.NDKFastSigsegv, s.Source(KeyNDKFastSigsegv), warns)
		}
	}
	// 0 empties the file's list and the auto one: Arknights off, listed as pinned
	s, _ := Load(dir, envOf2(map[string]string{NDKFastSigsegvEnv: "0"}))
	if nd := s.Fixed(); !reflect.DeepEqual(nd, []string{"guest.ndk_fast_sigsegv = 固定为 []（环境变量 MODAVD_NDK_FAST_SIGSEGV）"}) {
		t.Errorf("Fixed with 0 = %q", nd)
	}
	if s, warns := Load(t.TempDir(), envOf2(map[string]string{NDKFastSigsegvEnv: "0"})); len(warns) != 0 || s.NDKFastSigsegv != nil {
		t.Errorf("0 without a file: %q %q", s.NDKFastSigsegv, warns)
	}
	s, _ = Load(dir, envOf2(map[string]string{NDKFastSigsegvEnv: "com.c.d,org.e.f"}))
	if nd := s.Fixed(); !reflect.DeepEqual(nd, []string{`guest.ndk_fast_sigsegv = 固定为 ["com.c.d", "org.e.f"]（环境变量 MODAVD_NDK_FAST_SIGSEGV）`}) {
		t.Errorf("Fixed = %q", nd)
	}
	for _, bad := range []string{",", " , ", "1", "on", "com", "com.a.b;SecretMarker", "com.a.b,SecretMarker", "auto,com.c.d"} {
		s, warns := Load(dir, envOf2(map[string]string{NDKFastSigsegvEnv: bad}))
		if !reflect.DeepEqual(s.NDKFastSigsegv, []string{"com.a.b"}) || s.Source(KeyNDKFastSigsegv) != File ||
			!reflect.DeepEqual(warns, []string{warning}) {
			t.Errorf("%q: got %q %v %q", bad, s.NDKFastSigsegv, s.Source(KeyNDKFastSigsegv), warns)
		}
	}
	// empty is not set, nor is auto
	for _, v := range []string{"", "auto", " Auto "} {
		if s, warns := Load(dir, envOf2(map[string]string{NDKFastSigsegvEnv: v})); len(warns) != 0 || s.Source(KeyNDKFastSigsegv) != File {
			t.Errorf("variable %q: %v %q", v, s.Source(KeyNDKFastSigsegv), warns)
		}
	}
	if s, warns := Load(t.TempDir(), envOf2(map[string]string{NDKFastSigsegvEnv: "auto"})); len(warns) != 0 ||
		s.Source(KeyNDKFastSigsegv) != Auto || !reflect.DeepEqual(s.NDKFastSigsegv, defaultNoSigsegv) {
		t.Errorf("auto without a file: %q %v %q", s.NDKFastSigsegv, s.Source(KeyNDKFastSigsegv), warns)
	}
}

// ndk_direct_chain (ModAVD/ModAVD#489) is a second package list with its own key and variable: auto is Arknights,
// the file's array replaces it, [] and MODAVD_NDK_DIRECT_CHAIN=0 turn it off, and it never touches ndk_fast_sigsegv.
func TestDirectChainList(t *testing.T) {
	s, warns := Load(t.TempDir(), noEnv)
	if len(warns) != 0 || !reflect.DeepEqual(s.NDKDirectChain, defaultDirectChain) || s.Source(KeyNDKDirectChain) != Auto {
		t.Fatalf("no file: %q %q", s.NDKDirectChain, warns)
	}
	if !strings.Contains(string(Template(engine.Classic)), "\n# ndk_direct_chain = \"auto\"\n") {
		t.Errorf("template:\n%s", Template(engine.Classic))
	}
	dir := t.TempDir()
	write(t, dir, "[guest]\nndk_direct_chain = [\"com.hypergryph.arknights\"]\nndk_fast_sigsegv = []\n")
	s, warns = Load(dir, noEnv)
	if len(warns) != 0 || !reflect.DeepEqual(s.NDKDirectChain, []string{"com.hypergryph.arknights"}) || s.NDKFastSigsegv != nil {
		t.Fatalf("file: %q %q %q", s.NDKDirectChain, s.NDKFastSigsegv, warns)
	}
	if nd := s.Fixed(); !reflect.DeepEqual(nd, []string{
		"guest.ndk_fast_sigsegv = 固定为 []（modavd.toml 第 3 行）",
		`guest.ndk_direct_chain = 固定为 ["com.hypergryph.arknights"]（modavd.toml 第 2 行）`}) {
		t.Errorf("Fixed = %q", nd)
	}
	write(t, dir, "[guest]\nndk_direct_chain = []\n")
	if s, warns := Load(dir, noEnv); len(warns) != 0 || s.NDKDirectChain != nil ||
		!reflect.DeepEqual(s.NDKFastSigsegv, defaultNoSigsegv) {
		t.Errorf("[]: %q %q %q", s.NDKDirectChain, s.NDKFastSigsegv, warns)
	}
	write(t, dir, "[guest]\nndk_direct_chain = [\"com.a.b\"]\n")
	if s, warns := Load(dir, envOf2(map[string]string{NDKDirectChainEnv: "0"})); len(warns) != 0 || s.NDKDirectChain != nil ||
		s.Source(KeyNDKDirectChain) != Env || !reflect.DeepEqual(s.NDKFastSigsegv, defaultNoSigsegv) {
		t.Errorf("variable 0: %q %v %q", s.NDKDirectChain, s.Source(KeyNDKDirectChain), warns)
	}
	s, warns = Load(dir, envOf2(map[string]string{NDKDirectChainEnv: "on"}))
	if !reflect.DeepEqual(s.NDKDirectChain, []string{"com.a.b"}) || !reflect.DeepEqual(warns,
		[]string{"环境变量 MODAVD_NDK_DIRECT_CHAIN 的值不认识，这次没用它：写英文逗号隔开的包名，写 0 表示一个都不要，写 auto 跟随推荐"}) {
		t.Errorf("variable on: %q %q", s.NDKDirectChain, warns)
	}
	// the file's "auto": the recommended list, not pinned
	write(t, dir, "[guest]\nndk_direct_chain = \"AUTO\"\n")
	if s, warns := Load(dir, noEnv); len(warns) != 0 || !reflect.DeepEqual(s.NDKDirectChain, defaultDirectChain) ||
		s.Source(KeyNDKDirectChain) != Auto {
		t.Errorf("auto: %q %v %q", s.NDKDirectChain, s.Source(KeyNDKDirectChain), warns)
	}
}

// defaultBridgeGames is what bridge_games' auto stands for: Onmyoji's 7 channel packages and Ruyuan's China server,
// the list built into the execution bridge (ModAVD/ModAVD#506). Not Arknights.
var defaultBridgeGames = []string{"com.netease.onmyoji", "com.netease.onmyoji.wyzymnqsd_cps", "com.netease.onmyoji.bili",
	"com.netease.onmyoji.huawei", "com.netease.onmyoji.nearme.gamecenter", "com.netease.onmyoji.vivo", "com.tencent.tmgp.yys.zqb",
	"com.lingxigames.yuan.cn"}

// bridge_games (ModAVD/ModAVD#506) is a package list with its own key and variable: auto is the recommended list, the
// file's array replaces it as a whole, [] and MODAVD_BRIDGE_GAMES=0 are none, and it touches no other list. Describe
// words it as the summary does.
func TestBridgeGamesList(t *testing.T) {
	const autoText = "auto（阴阳师（7 个渠道包）、如鸢国服）"
	s, warns := Load(t.TempDir(), noEnv)
	if len(warns) != 0 || !reflect.DeepEqual(s.BridgeGames, defaultBridgeGames) || s.Source(KeyBridgeGames) != Auto ||
		len(s.Fixed()) != 0 || s.Describe(KeyBridgeGames) != autoText {
		t.Fatalf("no file: %q %q %q", s.BridgeGames, warns, s.Describe(KeyBridgeGames))
	}
	tpl := string(Template(engine.Classic))
	for _, want := range []string{
		"\n# auto 现在是：阴阳师（7 个渠道包）、如鸢国服。想固定就写包名列表",
		"\n# auto is now: Onmyoji (7 channel packages), Ruyuan China server. To pin it",
		"\n# bridge_games = \"auto\"\n",
	} {
		if !strings.Contains(tpl, want) {
			t.Errorf("template lacks %q:\n%s", want, tpl)
		}
	}
	dir := t.TempDir()
	write(t, dir, "[guest]\nbridge_games = [\"com.hypergryph.arknights\", \"com.netease.onmyoji\"]\nndk_direct_chain = []\n")
	s, warns = Load(dir, noEnv)
	if len(warns) != 0 || !reflect.DeepEqual(s.BridgeGames, []string{"com.hypergryph.arknights", "com.netease.onmyoji"}) ||
		s.Source(KeyBridgeGames) != File || s.NDKDirectChain != nil || !reflect.DeepEqual(s.NDKFastSigsegv, defaultNoSigsegv) {
		t.Fatalf("file: %q %q %q", s.BridgeGames, s.NDKDirectChain, warns)
	}
	if got := s.Describe(KeyBridgeGames); got != `固定为 ["com.hypergryph.arknights", "com.netease.onmyoji"]（modavd.toml 第 2 行）` {
		t.Errorf("Describe = %q", got)
	}
	if nd := s.Fixed(); !reflect.DeepEqual(nd, []string{
		`guest.bridge_games = 固定为 ["com.hypergryph.arknights", "com.netease.onmyoji"]（modavd.toml 第 2 行）`,
		"guest.ndk_direct_chain = 固定为 []（modavd.toml 第 3 行）"}) {
		t.Errorf("Fixed = %q", nd)
	}
	// [] is none, pinned
	write(t, dir, "[guest]\nbridge_games = []\n")
	if s, warns := Load(dir, noEnv); len(warns) != 0 || s.BridgeGames != nil || s.Source(KeyBridgeGames) != File ||
		s.Describe(KeyBridgeGames) != "固定为 []（modavd.toml 第 2 行）" {
		t.Errorf("[]: %q %q %q", s.BridgeGames, warns, s.Describe(KeyBridgeGames))
	}
	// the variable: a list, 0 for none, auto as if unset, anything else a warning and the file
	write(t, dir, "[guest]\nbridge_games = [\"com.a.b\"]\n")
	for v, want := range map[string][]string{"com.c.d, org.e.f": {"com.c.d", "org.e.f"}, "0": nil} {
		s, warns := Load(dir, envOf2(map[string]string{BridgeGamesEnv: v}))
		if len(warns) != 0 || !reflect.DeepEqual(s.BridgeGames, want) || s.Source(KeyBridgeGames) != Env {
			t.Errorf("variable %q: %q %v %q", v, s.BridgeGames, s.Source(KeyBridgeGames), warns)
		}
	}
	if s, _ := Load(dir, envOf2(map[string]string{BridgeGamesEnv: "0"})); s.Describe(KeyBridgeGames) != "固定为 []（环境变量 MODAVD_BRIDGE_GAMES）" {
		t.Errorf("Describe with 0 = %q", s.Describe(KeyBridgeGames))
	}
	for _, v := range []string{"auto", " AUTO "} {
		if s, warns := Load(dir, envOf2(map[string]string{BridgeGamesEnv: v})); len(warns) != 0 || s.Source(KeyBridgeGames) != File ||
			!reflect.DeepEqual(s.BridgeGames, []string{"com.a.b"}) {
			t.Errorf("variable %q: %q %v %q", v, s.BridgeGames, s.Source(KeyBridgeGames), warns)
		}
	}
	s, warns = Load(dir, envOf2(map[string]string{BridgeGamesEnv: "on"}))
	if !reflect.DeepEqual(s.BridgeGames, []string{"com.a.b"}) || !reflect.DeepEqual(warns,
		[]string{"环境变量 MODAVD_BRIDGE_GAMES 的值不认识，这次没用它：写英文逗号隔开的包名，写 0 表示一个都不要，写 auto 跟随推荐"}) {
		t.Errorf("variable on: %q %q", s.BridgeGames, warns)
	}
	// the file's "auto": the recommended list, not pinned; a value not understood is auto with a warning
	write(t, dir, "[guest]\nbridge_games = \"auto\"\n")
	if s, warns := Load(dir, noEnv); len(warns) != 0 || !reflect.DeepEqual(s.BridgeGames, defaultBridgeGames) ||
		s.Source(KeyBridgeGames) != Auto {
		t.Errorf("auto: %q %v %q", s.BridgeGames, s.Source(KeyBridgeGames), warns)
	}
	// a boolean reads as for a boolean switch (ModAVD/ModAVD#572): true is auto, not pinned; false is [] pinned
	write(t, dir, "[guest]\nbridge_games = true\n")
	if s, warns := Load(dir, noEnv); len(warns) != 0 || !reflect.DeepEqual(s.BridgeGames, defaultBridgeGames) ||
		s.Source(KeyBridgeGames) != Auto {
		t.Errorf("true: %q %v %q", s.BridgeGames, s.Source(KeyBridgeGames), warns)
	}
	write(t, dir, "[guest]\nbridge_games = false\n")
	if s, warns := Load(dir, noEnv); len(warns) != 0 || s.BridgeGames != nil || s.Source(KeyBridgeGames) != File ||
		s.Describe(KeyBridgeGames) != "固定为 false（modavd.toml 第 2 行）" {
		t.Errorf("false: %q %v %q", s.BridgeGames, s.Source(KeyBridgeGames), warns)
	}
	// a value not understood is auto with a warning
	write(t, dir, "[guest]\nbridge_games = 3\n")
	if s, warns := Load(dir, noEnv); !reflect.DeepEqual(s.BridgeGames, defaultBridgeGames) || !reflect.DeepEqual(warns, []string{
		`modavd.toml 第 2 行 guest.bridge_games 的值不认识（只能是 "auto" 或 true（跟随推荐），false（关掉，等于 []），或者英文双引号括起来的包名列表，比如 ["com.hypergryph.arknights"]），` +
			"按 auto（阴阳师（7 个渠道包）、如鸢国服）"}) {
		t.Errorf("3: %q %q", s.BridgeGames, warns)
	}
	if got := s.Describe("guest.no_such_switch"); got != "" {
		t.Errorf("Describe of an unknown key = %q", got)
	}
}

// data_prefetch (ModAVD/ModAVD#525): auto is on, false in the file or 0 in the variable turns it off, the variable wins,
// and the template names it under [host].
func TestDataPrefetchSwitch(t *testing.T) {
	dir := t.TempDir()
	if s, warns := Load(dir, noEnv); !s.DataPrefetch || s.Source(KeyDataPrefetch) != Auto || len(warns) != 0 {
		t.Fatalf("no file: %v %v %q", s.DataPrefetch, s.Source(KeyDataPrefetch), warns)
	}
	write(t, dir, "[host]\ndata_prefetch = false\n")
	s, warns := Load(dir, noEnv)
	if s.DataPrefetch || s.Source(KeyDataPrefetch) != File || len(warns) != 0 ||
		s.Origin(KeyDataPrefetch) != "modavd.toml 第 2 行 data_prefetch = false" {
		t.Fatalf("file false: %v %v %q %q", s.DataPrefetch, s.Source(KeyDataPrefetch), warns, s.Origin(KeyDataPrefetch))
	}
	if got := s.Describe(KeyDataPrefetch); got != "固定为 false（modavd.toml 第 2 行）" {
		t.Errorf("Describe = %q", got)
	}
	write(t, dir, "[host]\ndata_prefetch = true\n")
	if s, _ := Load(dir, noEnv); !s.DataPrefetch || s.Source(KeyDataPrefetch) != File {
		t.Errorf("file true: %v %v", s.DataPrefetch, s.Source(KeyDataPrefetch))
	}
	// the variable wins over the file; auto in it is as unset
	s, warns = Load(dir, envOf2(map[string]string{"MODAVD_DATA_PREFETCH": "0"}))
	if s.DataPrefetch || s.Source(KeyDataPrefetch) != Env || len(warns) != 0 ||
		s.Origin(KeyDataPrefetch) != "MODAVD_DATA_PREFETCH=0" {
		t.Errorf("env 0: %v %v %q %q", s.DataPrefetch, s.Source(KeyDataPrefetch), warns, s.Origin(KeyDataPrefetch))
	}
	if s, _ := Load(dir, envOf2(map[string]string{"MODAVD_DATA_PREFETCH": "auto"})); !s.DataPrefetch || s.Source(KeyDataPrefetch) != File {
		t.Errorf("env auto: %v %v", s.DataPrefetch, s.Source(KeyDataPrefetch))
	}
	// a value that is not understood is not a switch's value
	write(t, dir, "[guest]\ndata_prefetch = false\n")
	if s, warns := Load(dir, noEnv); !s.DataPrefetch || len(warns) != 1 || !strings.Contains(warns[0], "[host]") {
		t.Errorf("wrong table: %v %q", s.DataPrefetch, warns)
	}
	tmpl := string(Template(engine.Classic))
	if i, j := strings.Index(tmpl, "[host]"), strings.Index(tmpl, "# data_prefetch = \"auto\""); i < 0 || j < i ||
		!strings.Contains(tmpl, "auto 现在是：开") || strings.Index(tmpl, "[guest]") < j {
		t.Errorf("template: data_prefetch not under [host]")
	}
}

// TestTemplatePerEngine: a new-engine instance's template says the data disk
// prefetch reads its own overlay and never names the classic data disk file; the
// classic template keeps its own text.
func TestTemplatePerEngine(t *testing.T) {
	classic := string(Template(engine.Classic))
	if !strings.Contains(classic, "userdata-qemu.img.qcow2") {
		t.Errorf("classic template does not name the classic data disk")
	}
	next := string(Template(engine.Next))
	if strings.Contains(next, "userdata-qemu.img.qcow2") {
		t.Errorf("new-engine template names the classic data disk")
	}
	if strings.Contains(next, "userdata.img.qcow2") != nextTemplateHas(KeyDataPrefetch) {
		t.Errorf("new-engine template does not name its own overlay")
	}
}

// nextTemplateHas: whether the new engine's template lists the switch on this computer (TestNextTemplateKeys).
func nextTemplateHas(key string) bool {
	keys, limited := map[engine.ProcessModel][]string{
		engine.LinuxNextProcess: {KeyCCDAffinity, KeyNextHostComposer, KeyNextSystemGPUMem, KeyNextGPUCheck, KeyNextKernelSU, KeyNextLinkerAlias,
			KeyNextTranslator, KeyCaptivePortalHTTPSURL, KeyNextRenderMode, KeyNextGraphics,
			KeyNextSoCMaker, KeyNextSoCModel, KeyNextGLVendor, KeyNextGLRenderer, KeyResolution},
		engine.DarwinNextProcess: {KeyCaptivePortalHTTPSURL, KeyResolution},
	}[engine.Next.Runtime().Process]
	o, _ := optionOf(key)
	return slices.Contains(keys, key) || !limited && !o.classicOnly && key != KeyNextLinkerAlias && key != KeyNextGraphics
}

// TestNextTemplateKeys: a new-engine instance gets only the switches that work on this computer, in a new file and when
// an older one is completed. What the older file says is kept.
func TestNextTemplateKeys(t *testing.T) {
	next := string(Template(engine.Next))
	dir := t.TempDir()
	const older = "[guest]\nnext_wifi = \"off\"\n[emulator]\nnext_host_composer = \"off\"\n"
	write(t, dir, older)
	added, err := Complete(dir, engine.Next)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range options {
		want := nextTemplateHas(o.key)
		if strings.Contains(next, "\n# "+o.name()+" = ") != want {
			t.Errorf("%s in the template: want %v", o.key, want)
		}
		if want = want && !strings.Contains(older, o.name()); slices.Contains(added, o.key) != want {
			t.Errorf("%s added to an older file: want %v", o.key, want)
		}
	}
	for _, sec := range sections {
		has := slices.ContainsFunc(options, func(o option) bool { return o.section() == sec && nextTemplateHas(o.key) })
		if strings.Contains(next, "\n["+sec+"]\n") != has {
			t.Errorf("table [%s]: want %v", sec, has)
		}
	}
	if windows := engine.Next.Runtime().Process == engine.WindowsNextProcess; strings.Contains(next, "# host_gpu = ") != windows {
		t.Errorf("host_gpu: want %v", windows)
	}
	if s, w := Load(dir, noEnv); s.NextWiFi != "off" || s.NextHostComposer != "off" || len(w) != 0 {
		t.Errorf("the older file's values: %+v %v", s, w)
	}
}

// TestBakeLibPatches: on by default (auto); false in [guest] or MODAVD_BAKE_LIB_PATCHES=0 turns it off, and the
// variable wins over the file.
func TestBakeLibPatches(t *testing.T) {
	dir := t.TempDir()
	if s, _ := Load(dir, noEnv); !s.BakeLibPatches || s.Source(KeyBakeLibPatches) != Auto {
		t.Fatalf("default: %+v", s)
	}
	write(t, dir, "[guest]\nbake_lib_patches = false\n")
	s, warns := Load(dir, noEnv)
	if len(warns) != 0 || s.BakeLibPatches || s.Origin(KeyBakeLibPatches) != "modavd.toml 第 2 行 bake_lib_patches = false" {
		t.Errorf("file: %+v %q %q", s, warns, s.Origin(KeyBakeLibPatches))
	}
	if s, _ := Load(dir, envOf2(map[string]string{"MODAVD_BAKE_LIB_PATCHES": "1"})); !s.BakeLibPatches || s.Source(KeyBakeLibPatches) != Env {
		t.Errorf("variable over the file: %+v", s)
	}
	if s, _ := Load(t.TempDir(), envOf2(map[string]string{"MODAVD_BAKE_LIB_PATCHES": "0"})); s.BakeLibPatches {
		t.Errorf("variable 0: %+v", s)
	}
}

func TestNextKernelSUSetting(t *testing.T) {
	dir := t.TempDir()
	for val, want := range map[string]string{"auto": "on", "on": "on", "off": "off", "bad": "on"} {
		write(t, dir, "[guest]\nnext_kernelsu = \""+val+"\"\n")
		s, warnings := Load(dir, noEnv)
		if s.NextKernelSU != want || (len(warnings) > 0) != (val == "bad") {
			t.Errorf("%s: %s %v", val, s.NextKernelSU, warnings)
		}
	}
	next := string(Template(engine.Next))
	if !nextTemplateHas(KeyNextKernelSU) {
		return
	}
	if strings.Contains(string(Template(engine.Classic)), "next_kernelsu") || !strings.Contains(next, `# next_kernelsu = "auto"   # auto | on | off`) || !strings.Contains(next, "加载 KernelSU") || !strings.Contains(next, "Load KernelSU") {
		t.Fatal("wrong template")
	}
}

func TestNextLinkerAliasSetting(t *testing.T) {
	dir := t.TempDir()
	if s, warnings := Load(dir, noEnv); s.NextLinkerAlias || s.Source(KeyNextLinkerAlias) != Auto || len(warnings) != 0 {
		t.Fatalf("default: %+v %v", s, warnings)
	}
	for _, tc := range []struct {
		value   string
		want    bool
		source  Source
		invalid bool
	}{
		{`"auto"`, false, Auto, false},
		{"true", true, File, false},
		{"false", false, File, false},
		{`"true"`, false, Auto, true},
	} {
		write(t, dir, "[guest]\nnext_linker_alias = "+tc.value+"\n")
		s, warnings := Load(dir, noEnv)
		if s.NextLinkerAlias != tc.want || s.Source(KeyNextLinkerAlias) != tc.source || s.Source(KeyNextKernelSU) != Auto ||
			s.Invalid(KeyNextLinkerAlias) != tc.invalid || (len(warnings) > 0) != tc.invalid {
			t.Errorf("%s: %+v %v", tc.value, s, warnings)
		}
	}
}

func TestNextLinkerAliasTemplate(t *testing.T) {
	const line = `# next_linker_alias = "auto"`
	for _, k := range []engine.Kind{engine.Classic, engine.Next} {
		want := runtime.GOOS == "linux" && k == engine.Next
		before, _, found := strings.Cut(string(Template(k)), line)
		if found != want {
			t.Errorf("unexpected linker alias template for %v", k)
		}
		if found {
			comment := before[strings.LastIndex(before, "\n\n")+1:]
			for _, hint := range []string{"Google Play", `next_kernelsu = "on"`, "adb shell", "root", "冷启动", "cold boot"} {
				if !strings.Contains(comment, hint) {
					t.Errorf("missing linker alias hint %q", hint)
				}
			}
		}
		dir := t.TempDir()
		write(t, dir, "[guest]\nnext_kernelsu = \"on\"\nnext_translator = \"digitalis\"\n")
		added, err := Complete(dir, k)
		if err != nil || slices.Contains(added, KeyNextLinkerAlias) != want {
			t.Fatalf("complete %v: added %q, error %v", k, added, err)
		}
		if s, w := Load(dir, noEnv); s.NextLinkerAlias || s.Source(KeyNextKernelSU) != File ||
			s.NextTranslator != "digitalis" || s.Source(KeyNextTranslator) != File || len(w) != 0 {
			t.Errorf("completion changed settings: %+v %v", s, w)
		}
	}
}

func TestNextBalloonSetting(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		value, want string
		source      Source
	}{
		{"auto", "on", Auto},
		{"on", "on", File},
		{"off", "off", File},
		{"bad", "on", Auto},
	} {
		write(t, dir, "[guest]\nnext_balloon = \""+tc.value+"\"\n")
		s, warnings := Load(dir, noEnv)
		if s.NextBalloon != tc.want || s.Source(KeyNextBalloon) != tc.source || s.NextKernelSU != "on" ||
			(len(warnings) != 0) != (tc.value == "bad") {
			t.Errorf("%s: %+v %v", tc.value, s, warnings)
		}
	}
	next := string(Template(engine.Next))
	if !nextTemplateHas(KeyNextBalloon) {
		return
	}
	if strings.Contains(string(Template(engine.Classic)), "next_balloon") ||
		!strings.Contains(next, "# next_balloon = \"auto\"   # auto | on | off") ||
		!strings.Contains(next, "气球设备") || !strings.Contains(next, "balloon device") {
		t.Fatal("wrong balloon template")
	}
}

func TestNextWiFiSetting(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		value, want string
		source      Source
	}{
		{"auto", "on", Auto},
		{"on", "on", File},
		{"off", "off", File},
		{"bad", "on", Auto},
	} {
		write(t, dir, "[guest]\nnext_wifi = \""+tc.value+"\"\n")
		s, warnings := Load(dir, noEnv)
		if s.NextWiFi != tc.want || s.Source(KeyNextWiFi) != tc.source || (len(warnings) != 0) != (tc.value == "bad") {
			t.Errorf("%s: %+v %v", tc.value, s, warnings)
		}
	}
	if strings.Contains(string(Template(engine.Classic)), "next_wifi") ||
		strings.Contains(string(Template(engine.Next)), "# next_wifi = \"auto\"   # auto | on | off") != nextTemplateHas(KeyNextWiFi) {
		t.Fatal("wrong next_wifi template")
	}
}

func TestNextMinitouchSetting(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		value, want string
		source      Source
	}{
		{"auto", "on", Auto},
		{"on", "on", File},
		{"off", "off", File},
		{"bad", "on", Auto},
	} {
		write(t, dir, "[guest]\nnext_minitouch = \""+tc.value+"\"\n")
		s, warnings := Load(dir, noEnv)
		if s.NextMinitouch != tc.want || s.Source(KeyNextMinitouch) != tc.source || s.NextKernelSU != "on" ||
			(len(warnings) != 0) != (tc.value == "bad") {
			t.Errorf("%s: %+v %v", tc.value, s, warnings)
		}
	}
	next := string(Template(engine.Next))
	if !nextTemplateHas(KeyNextMinitouch) {
		return
	}
	if strings.Contains(string(Template(engine.Classic)), "next_minitouch") ||
		!strings.Contains(next, "# next_minitouch = \"auto\"   # auto | on | off") ||
		!strings.Contains(next, "minitouch") || !strings.Contains(next, "primary touchscreen") {
		t.Fatal("wrong minitouch template")
	}
}

func TestNextHostComposerSetting(t *testing.T) {
	dir := t.TempDir()
	for val, want := range map[string]string{"auto": "on", "on": "on", "off": "off", "bad": "on"} {
		write(t, dir, "[emulator]\nnext_host_composer = \""+val+"\"\n")
		s, w := Load(dir, noEnv)
		if s.NextHostComposer != want || (len(w) != 0) != (val == "bad") {
			t.Errorf("%s: %s %v", val, s.NextHostComposer, w)
		}
	}
	next := string(Template(engine.Next))
	if !nextTemplateHas(KeyNextHostComposer) {
		return
	}
	const autoLine = "# next_host_composer = \"auto\"   # auto | on | off\n"
	if !strings.Contains(next, autoLine) ||
		strings.Contains(string(Template(engine.Classic)), "next_host_composer") {
		t.Fatal("composer switch must appear as commented auto in Next template only")
	}
	write(t, dir, strings.Replace(next, autoLine, strings.TrimPrefix(autoLine, "# "), 1))
	s, warnings := Load(dir, noEnv)
	if len(warnings) != 0 || s.NextHostComposer != "on" || s.Source(KeyNextHostComposer) != Auto {
		t.Fatalf("uncommented composer switch: %q, source %v, warnings %v", s.NextHostComposer, s.Source(KeyNextHostComposer), warnings)
	}
}

// Switches only the classic engine reads (ModAVD/ModAVD#821): a new-engine instance's template leaves them out, and
// where someone wrote one anyway the start's log and the problem report say that it has no effect. qos_boost works on
// both.
func TestClassicOnlySwitches(t *testing.T) {
	type classicOnlyCase struct {
		name, text string
		env        string
		k          engine.Kind
		want       string // in the summary; in the start's log too when pinned
		pinned     bool
	}
	if s := string(Template(engine.Next)); strings.Contains(s, "# qos_boost = ") != nextTemplateHas(KeyQoSBoost) {
		t.Error("the new engine's template lacks qos_boost")
	}
	for _, sw := range []struct{ key, env, off, auto string }{
		{KeyWHPXKernelIRQChip, "", `"off"`, "交给虚拟化层，Windows 10、11 都交"},
		{KeySyncIO, "MODAVD_SYNC_IO", "false", "开"},
		{KeyGfxWatchdogPatch, "MODAVD_GFX_WD_PATCH", "false", "开"},
		{KeyNDKTablePatch, "MODAVD_NDK_TABLE_PATCH", "false", "开"},
		{KeyBakeLibPatches, "MODAVD_BAKE_LIB_PATCHES", "false", "开"},
	} {
		section, name, _ := strings.Cut(sw.key, ".")
		if s := string(Template(engine.Classic)); !strings.Contains(s, "# "+name+" = ") {
			t.Errorf("the classic template lacks %s", name)
		}
		if s := string(Template(engine.Next)); strings.Contains(s, name) {
			t.Errorf("the new engine's template has %s", name)
		}
		dir := t.TempDir()
		write(t, dir, "["+section+"]\n")
		if added, err := Complete(dir, engine.Next); err != nil || slices.Contains(added, sw.key) {
			t.Errorf("completed with %s: %q, %v", sw.key, added, err)
		}
		text := "[" + section + "]\n" + name + " = " + sw.off + "\n"
		cases := []classicOnlyCase{
			{"classic auto", "", "", engine.Classic, "auto（" + sw.auto + "）", false},
			{"classic pinned", text, "", engine.Classic, "固定为 " + sw.off + "（modavd.toml 第 2 行）", true},
			{"new engine auto", "", "", engine.Next, "新引擎不用这个开关", false},
			{"new engine pinned", text, "", engine.Next, "固定为 " + sw.off + "（modavd.toml 第 2 行），新引擎不用这个开关", true},
		}
		env := sw.env
		if env == "" {
			// the emulator's own variable, which the new QEMU does not read either
			env = IRQChipEnv
			cases = append(cases, classicOnlyCase{"new engine variable", "", "0", engine.Next, "由模拟器按环境变量 " + env + " 决定，新引擎不用这个开关", true})
		} else {
			cases = append(cases, classicOnlyCase{"new engine variable", "", "0", engine.Next, "固定为 false（环境变量 " + env + "），新引擎不用这个开关", true})
		}
		for _, c := range cases {
			t.Run(name+" "+c.name, func(t *testing.T) {
				dir := t.TempDir()
				write(t, dir, c.text)
				t.Setenv(env, c.env)
				want := sw.key + " = " + c.want
				if sum := Summary(dir, c.k, envOf2(map[string]string{env: c.env})); !slices.Contains(sum, want) {
					t.Errorf("summary lacks %q:\n%s", want, strings.Join(sum, "\n"))
				}
				var log []string
				BootSettings(1, dir, c.k, logx.New(func(_ logx.Level, msg string) { log = append(log, msg) }))
				if got := strings.Contains(strings.Join(log, "\n"), want); got != c.pinned {
					t.Errorf("in the start's log: %v, want %v: %q", got, c.pinned, log)
				}
			})
		}
	}
}

func TestNextDNS(t *testing.T) {
	for _, tc := range []struct {
		value, want string
		source      Source
		invalid     bool
	}{
		{`"auto"`, "auto", Auto, false},
		{`"OFF"`, "off", File, false},
		{`"8.8.8.8"`, "8.8.8.8", File, false},
		{`"8.8.8.8, 1.1.1.1"`, "8.8.8.8,1.1.1.1", File, false},
		{`"on"`, "auto", Auto, true},
		{`"dns.google"`, "auto", Auto, true},
		{`"8.8.8.8 -qemu"`, "auto", Auto, true},
		{`["8.8.8.8"]`, "auto", Auto, true},
	} {
		dir := t.TempDir()
		write(t, dir, "[emulator]\nnext_dns = "+tc.value+"\n")
		s, warnings := Load(dir, nil)
		if s.NextDNS != tc.want || s.Source(KeyNextDNS) != tc.source || s.Invalid(KeyNextDNS) != tc.invalid || (len(warnings) > 0) != tc.invalid {
			t.Errorf("%s: %q, source %v, invalid %t, warnings %q", tc.value, s.NextDNS, s.Source(KeyNextDNS), s.Invalid(KeyNextDNS), warnings)
		}
	}
	if onWindows := engine.Next.Runtime().Process == engine.WindowsNextProcess; strings.Contains(string(Template(engine.Classic)), "next_dns") ||
		strings.Contains(string(Template(engine.Next)), "# next_dns = \"auto\"") != onWindows {
		t.Error("wrong next_dns template")
	}
}
