//go:build linux && amd64

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/boot"
	"modavd/internal/emu/watch"
	"modavd/internal/host"
	"modavd/internal/root"
)

// Run the real CLI, including its spawn helpers. Only the SDK is a fixture:
// separate executables with actual Linux process identities and TCP listeners.
func TestMain(m *testing.M) {
	dir := os.Getenv("MODAVD_LINUX_TEST_ROOT")
	if dir == "" {
		os.Exit(m.Run())
	}
	switch filepath.Base(os.Args[0]) {
	case "emulator-check":
		if !slices.Equal(os.Args[1:], []string{"accel"}) {
			os.Exit(2)
		}
		fmt.Println("accel:\n0\nKVM (version 12) is installed and usable.\naccel")
	case "emulator":
		r, _ := root.New(dir)
		if os.Getenv("MODAVD_GAME_WINDOW_GATE") != "" ||
			os.Args[0] != filepath.Join(r.EngineEmulatorDir(), "emulator") ||
			!slices.Contains(os.Args, "-no-window") || !slices.Contains(os.Args, "-no-qt") {
			os.Exit(2)
		}
		lock := filepath.Join(r.AvdHome(), root.AvdName(0)+".avd", "hardware-qemu.ini.lock")
		if err := os.WriteFile(lock, []byte(strconv.Itoa(os.Getpid())+"\x00"), 0600); err != nil {
			panic(err)
		}
		cmd := exec.Command(filepath.Join(r.EngineEmulatorDir(), "bin/qemu-system-x86_64"))
		if err := cmd.Run(); err != nil {
			panic(err)
		}
		os.Remove(lock)
	case "qemu-img":
		if len(os.Args) != 4 || os.Args[1] != "info" || os.Args[2] != "--output=json" {
			os.Exit(2)
		}
		base := filepath.Join(dir, "sdk", root.NextSystemImageTarget(), "encryptionkey.img")
		fmt.Printf(`{"backing-filename":%q}`, base)
	case "qemu-system-x86_64":
		r, _ := root.New(dir)
		if err := os.WriteFile(filepath.Join(r.AvdHome(), "mas_0.avd", "encryptionkey.img.qcow2"), nil, 0600); err != nil {
			panic(err)
		}
		running := filepath.Join(dir, "avd/running")
		if err := os.MkdirAll(running, 0700); err != nil {
			panic(err)
		}
		record := filepath.Join(running, fmt.Sprintf("pid_%d.ini", os.Getpid()))
		data := fmt.Sprintf("avd.dir=%s\navd.id=mas_0\nport.serial=%d\nport.adb=%d\n",
			filepath.Join(r.AvdHome(), "mas_0.avd"), r.Ports().Console(0), r.Ports().Adb(0))
		if err := os.WriteFile(record, []byte(data), 0600); err != nil {
			panic(err)
		}
		listenUntil(dir, r.Ports().Adb(0), "stop")
		os.Remove(record)
	case "fishtank":
		r, _ := root.New(dir)
		console := strconv.Itoa(r.Ports().Console(0))
		if os.Getenv("MODAVD_FISHTANK_ROOT") != dir ||
			os.Getenv("MODAVD_WINDOW_CONSOLE") != console || os.Getenv("MODAVD_INSTANCE_INDEX") != "0" ||
			os.Getenv("ANDROID_ADB_SERVER_PORT") != strconv.Itoa(r.AdbServerPort()) ||
			os.Getenv("ANDROID_EMULATOR_DISCOVERY_DIR") != dir ||
			!slices.Equal(os.Args[1:], []string{"@mas_0", "-fishtank", console, "-no-metrics", "-no-snapshot", "-no-audio"}) {
			os.Exit(2)
		}
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if records, err := filepath.Glob(filepath.Join(dir, "avd/running/pid_*.ini")); err != nil || len(records) == 0 {
				return
			}
		}
	case "adb":
		if len(os.Args) < 4 || os.Args[1] != "-P" || os.Getenv("ADB_SERVER_SOCKET") != "" {
			os.Exit(2)
		}
		port, _ := strconv.Atoi(os.Args[2])
		r, _ := root.New(dir)
		if port != r.AdbServerPort() && port != r.ScriptAdbServerPort() {
			os.Exit(2)
		}
		args := strings.Join(os.Args[3:], " ")
		switch {
		case args == "start-server":
			listenUntil(dir, port, "done")
		case strings.HasSuffix(args, "get-state"):
			fmt.Println("device")
		case strings.HasSuffix(args, "pm path com.example.game"):
			fmt.Println("package:/data/app/com.example.game/base.apk")
		case strings.Contains(args, "modavd-game-end"):
			id, err := os.ReadFile(filepath.Join(dir, "guest-boot-id"))
			if err != nil || !strings.Contains(args, "pidof com.example.game") || !strings.Contains(args, "dumpsys window windows") ||
				!strings.Contains(args, "modavd-activity-complete") || !strings.Contains(args, "modavd-window-complete") {
				os.Exit(2)
			}
			fmt.Printf("boot: %s\npid: 789\n", id)
			fmt.Println("top: topResumedActivity=ActivityRecord{ab u0 com.example.game/.Main t3}")
			fmt.Println("modavd-activity-complete")
			fmt.Println("Window #1 Window{fe u0 com.example.game/.Main}:")
			fmt.Println("mOwnerUid=10002 package=com.example.game appop=NONE")
			fmt.Println("mAttrs={(0,0)(fillxfill) ty=BASE_APPLICATION fmt=OPAQUE")
			fmt.Println("mDrawState=HAS_DRAWN\nisOnScreen=true\nisVisible=true\nmodavd-window-complete\nmodavd-game-end")
		case strings.HasSuffix(args, "am start -n com.example.game/.Main"):
			id, err := os.ReadFile(filepath.Join(dir, "guest-boot-id"))
			if err != nil || !strings.Contains(args, string(id)) || !strings.Contains(args, "/proc/sys/kernel/random/boot_id") || !strings.Contains(args, "exit 75") {
				os.Exit(2)
			}
			if err := os.WriteFile(filepath.Join(dir, "game-started"), nil, 0600); err != nil {
				panic(err)
			}
			fmt.Println("Starting: Intent { cmp=com.example.game/.Main }")
		case strings.Contains(args, "topResumedActivity"):
			if _, err := os.Stat(filepath.Join(dir, "game-started")); err == nil {
				fmt.Println("top: topResumedActivity=ActivityRecord{ab u0 com.example.game/.Main t3}")
			} else {
				fmt.Println("pid:\ntop: topResumedActivity=null")
			}
		case strings.Contains(args, "getprop sys.boot_completed"):
			fmt.Println("1")
			if strings.Contains(args, "boot_id") {
				if id, err := os.ReadFile(filepath.Join(dir, "guest-boot-id")); err == nil {
					fmt.Println(string(id))
				} else {
					fmt.Println("6ed16d5f-1444-40ad-a42e-b0f2b84420ad")
				}
			}
		case strings.HasSuffix(args, "settings --user 0 get secure modavd_refresh_rate_backup"):
			if err := os.WriteFile(filepath.Join(dir, "refresh"), nil, 0600); err != nil {
				panic(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "refresh-backup")); err == nil {
				fmt.Println("null:null")
			} else {
				fmt.Println("null")
			}
		case strings.HasSuffix(args, "settings --user 0 get system min_refresh_rate"):
			if _, err := os.Stat(filepath.Join(dir, "refresh-restored")); err == nil {
				fmt.Println("null\nnull")
			} else {
				fmt.Println("144.0\n144.0")
			}
		case strings.HasSuffix(args, "settings --user 0 delete system peak_refresh_rate && settings --user 0 delete system min_refresh_rate"):
			if err := os.WriteFile(filepath.Join(dir, "refresh-restored"), nil, 0600); err != nil {
				panic(err)
			}
		case strings.HasSuffix(args, "settings --user 0 delete secure modavd_refresh_rate_backup"):
			if err := os.Remove(filepath.Join(dir, "refresh-backup")); err != nil {
				panic(err)
			}
		case strings.HasSuffix(args, "shell sync"):
			os.WriteFile(filepath.Join(dir, "synced"), nil, 0600)
		case strings.HasSuffix(args, "svc power shutdown"):
			if err := os.Rename(filepath.Join(dir, "synced"), filepath.Join(dir, "stop")); err != nil {
				panic(err)
			}
		}
	default:
		main()
	}
	os.Exit(0)
}

func listenUntil(dir string, port int, signal string) {
	l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		panic(err)
	}
	defer l.Close()
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(dir); err != nil {
			return
		}
		if os.Remove(filepath.Join(dir, signal)) == nil {
			return
		}
	}
}

func TestLinuxNextLifecycle(t *testing.T) {
	dir := t.TempDir()
	if free, err := host.DiskFree(dir); err != nil || free < 8<<30 {
		t.Skip("not enough free space for the manager preflight")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	write := func(path string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0700); err != nil {
			t.Fatal(err)
		}
	}
	base := 0
	for n := 0; n < 100; n++ {
		b := 22000 + ((os.Getpid()+n)%100)*100
		if busy, err := host.BusyPorts([]int{b, b + 1, b + 2, b + 49, b + 50}); err == nil && len(busy) == 0 {
			base = b
			break
		}
	}
	if base == 0 {
		t.Skip("no free test port plan")
	}
	meta := []byte(fmt.Sprintf(`{"portBase":%d,"adbServerPort":%d,"scriptAdbServerPort":%d}`, base, base+50, base+49))
	write(filepath.Join(dir, "mas-avd.json"), meta)
	for _, path := range []string{"emulator/emulator", "emulator/qemu-img", "platform-tools/adb"} {
		write(filepath.Join(dir, "sdk", path), bin)
	}
	write(filepath.Join(dir, "sdk/emulator/source.properties"), []byte("Pkg.Revision=37.3.10\n"))
	for _, img := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img", "encryptionkey.img"} {
		write(filepath.Join(dir, "sdk/system-images/android-37.0/google_apis_playstore/x86_64", img), nil)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	run := func(ok bool, args ...string) map[string]any {
		t.Helper()
		t.Log(args)
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, append([]string{"--root", dir, "--json"}, args...)...)
		cmd.Env = []string{"MODAVD_LINUX_TEST_ROOT=" + dir, "HOME=" + dir, "XDG_RUNTIME_DIR=" + dir, "ADB_SERVER_SOCKET=invalid", "GORACE=atexit_sleep_ms=0"}
		cmd.Env = append(cmd.Env, "MODAVD_GAME_WINDOW_GATE=stale")
		out, err := cmd.Output()
		var res struct {
			OK   bool            `json:"ok"`
			Data json.RawMessage `json:"data"`
		}
		if json.Unmarshal(out, &res) != nil || res.OK != ok || (err == nil) != ok {
			if e, ok := err.(*exec.ExitError); ok {
				t.Log(string(e.Stderr))
			}
			t.Fatalf("%v: %v %s", args, err, out)
		}
		var data map[string]any
		json.Unmarshal(res.Data, &data)
		return data
	}
	run(true, "list")
	if check := run(true, "check"); check["ready"] != false {
		t.Fatal("ordinary SDK alone accepted as Next")
	}
	run(false, "create", "--index", "0", "--timeout", "10")
	if _, err := os.Stat(filepath.Join(dir, "avd/mas_0.avd")); !os.IsNotExist(err) {
		t.Fatal("created an AVD without Preview")
	}
	for _, path := range []string{"emulator", "emulator-check", "bin/qemu-system-x86_64"} {
		write(filepath.Join(r.EngineEmulatorDir(), path), bin)
	}
	props := filepath.Join(r.EngineEmulatorDir(), "source.properties")
	write(props, []byte("Pkg.Revision=37.3.10\nPkg.Path=emulator\n"))
	if r.LinuxPreviewReady() {
		t.Fatal("ordinary SDK metadata accepted as Preview")
	}
	write(props, []byte("Pkg.Revision=37.1.11\nPkg.Path=emulators;17204250\n"))
	for _, file := range []string{"qemu-img", "engine-next/emulator", "engine-next/emulator-check", "engine-next/bin/qemu-system-x86_64"} {
		path := filepath.Join(r.RuntimeSDK(), "emulator", file)
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		if len(r.MissingFor(root.NextEngineName)) == 0 {
			t.Fatalf("non-executable %s passed preflight", file)
		}
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	key := filepath.Join(r.RuntimeSDK(), root.NextSystemImageTarget(), "encryptionkey.img")
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.MissingFor(root.NextEngineName), root.NextSystemImageName) {
		t.Fatal("missing key backing accepted")
	}
	write(key, nil)
	if check := run(true, "check"); check["ready"] != true {
		t.Fatalf("not ready: %+v", check)
	}
	run(false, "components", "status", "--engine", "classic")
	components := run(true, "components", "status", "--engine", "next")
	if components["next"] != nil {
		t.Fatal("unexpected Windows package checks")
	}
	found := map[string]bool{}
	for _, row := range components["components"].([]any) {
		c := row.(map[string]any)
		found[c["id"].(string)] = c["installed"].(bool)
	}
	if installed, listed := found["window"]; !listed || installed || !found["emulator"] || !found["emulator-sdk"] {
		t.Fatalf("component status = %v", found)
	}
	run(false, "create", "--engine", "classic", "--index", "0")
	run(true, "create", "--index", "0", "--timeout", "30")
	updated := run(true, "set", "0", "--title", "Linux test")
	if instance, ok := updated["instance"].(map[string]any); !ok || instance["title"] != "Linux test" {
		t.Fatalf("set: %+v", updated)
	}
	for _, disk := range []string{"userdata-qemu.img", "userdata-qemu.img.qcow2"} {
		legacy := filepath.Join(r.AvdHome(), "mas_0.avd", disk)
		write(legacy, []byte("preserve me"))
		run(false, "start", "0", "--headless")
		if got, err := os.ReadFile(legacy); err != nil || string(got) != "preserve me" {
			t.Fatal("touched the previous SDK's disk")
		}
		if err := os.Remove(legacy); err != nil {
			t.Fatal(err)
		}
	}
	// No implicit SDK window and no QEMU started for a missing player.
	run(false, "start", "0", "--window")
	if start := run(true, "start", "0", "--headless", "--timeout", "10"); start["launched"] != true {
		t.Fatalf("start: %+v", start)
	}
	status := run(true, "status", "0")
	if info := run(true, "info", "0"); info["engine"] != "next" {
		t.Fatalf("engine = %v", info["engine"])
	}
	q, ok := adb.QemuOnAdbPort(r, base)
	if !ok || status["pid"] != float64(q.PID) || status["running"] != true || status["booted"] != true || status["window"] != false {
		t.Fatalf("status: %+v, QEMU: %+v", status, q)
	}
	other := t.TempDir()
	write(filepath.Join(other, "mas-avd.json"), meta)
	if err := os.Symlink(filepath.Join(dir, "sdk"), filepath.Join(other, "sdk")); err != nil {
		t.Fatal(err)
	}
	foreign, err := root.New(other)
	if err != nil {
		t.Fatal(err)
	}
	otherAVD := filepath.Join(foreign.AvdHome(), root.AvdName(0)+".avd")
	if err := os.MkdirAll(otherAVD, 0700); err != nil {
		t.Fatal(err)
	}
	if adb.QemuBelongsToNext(foreign, q, 0) {
		t.Fatal("same SDK and ports are not proof of ownership")
	}
	if up, err := adb.New(foreign, nil).EnsureServer(t.Context(), time.Second); up || err == nil {
		t.Fatal("accepted a different root's private server")
	}
	record := filepath.Join(dir, "avd/running", fmt.Sprintf("pid_%d.ini", q.PID))
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	write(record, append(data, []byte("avd.dir="+otherAVD+"\n")...))
	if adb.QemuBelongsToNext(r, q, 0) {
		t.Fatal("accepted conflicting registration")
	}
	run(false, "delete", "0", "--yes")
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if adb.QemuBelongsToNext(r, q, 0) {
		t.Fatal("used launcher's lock in place of a missing child registration")
	}
	write(record, data)
	// Leave the running guest alone when picking up a pending FPS change.
	if err := os.Remove(filepath.Join(dir, "refresh")); err != nil {
		t.Fatalf("no refresh sync on initial boot: %v", err)
	}
	run(true, "set", "0", "--fps", "144")
	if start := run(true, "start", "0", "--headless"); start["launched"] != false {
		t.Fatalf("adopt: %+v", start)
	}
	if _, err := os.Stat(filepath.Join(dir, "refresh")); !os.IsNotExist(err) {
		t.Fatalf("ordinary adoption touched refresh settings: %v", err)
	}
	// Model the marker left by a cancelled cold boot on an initialized
	// instance. Android still has 144 Hz settings, QEMU started at 60 Hz,
	// and config.ini already requests 144 Hz again for the following boot.
	store := boot.SetupStore{Root: r}
	marker, err := json.Marshal(boot.SetupMarker{
		QemuPID: q.PID, QemuCreated: q.Created, ValidUntil: time.Now().Add(time.Minute).Unix(),
		Orientation: "landscape",
	})
	if err != nil {
		t.Fatal(err)
	}
	write(store.Path(0), marker)
	write(filepath.Join(r.AvdHome(), "mas_0.avd", "hardware-qemu.ini"), []byte("hw.lcd.vsync = 60\n"))
	write(filepath.Join(dir, "refresh-backup"), nil)
	if start := run(true, "start", "0", "--headless"); start["launched"] != false {
		t.Fatalf("resuming setup relaunched QEMU: %+v", start)
	}
	if _, err := os.Stat(filepath.Join(dir, "refresh-restored")); err != nil {
		t.Fatalf("resumed cold boot did not restore Android refresh settings: %v", err)
	}
	for _, path := range []string{store.Path(0), filepath.Join(dir, "refresh-backup")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("resumed setup left %s: %v", path, err)
		}
	}
	if err := os.Remove(filepath.Join(dir, "refresh")); err != nil {
		t.Fatal(err)
	}
	// A guest-only reboot also owes setup, but the display never restarted.
	records := watch.Service{Root: r}
	const nextID = "51aa2091-98e2-4526-a624-d0f0c379ad43"
	if before, ok := records.ReadBootRecord(0); !ok || !before.GuestRebooted(q, nextID) {
		t.Fatalf("missing previous boot identity: %+v", before)
	}
	write(filepath.Join(dir, "guest-boot-id"), []byte(nextID))
	if start := run(true, "start", "0", "--headless"); start["launched"] != false {
		t.Fatalf("guest reboot relaunched QEMU: %+v", start)
	}
	if after, ok := records.ReadBootRecord(0); !ok || !after.Names(q) || after.BootID != nextID {
		t.Fatalf("guest reboot not recorded: %+v", after)
	}
	if _, err := os.Stat(filepath.Join(dir, "refresh")); !os.IsNotExist(err) {
		t.Fatalf("guest reboot touched refresh settings: %v", err)
	}
	run(false, "start", "0", "--window")
	layout := r.WindowProgramLayout()
	for _, name := range layout.RequiredFiles() {
		write(filepath.Join(layout.Dir, name), nil)
	}
	write(layout.Exe(), bin)
	var windowPID float64
	for range 2 {
		if start := run(true, "start", "0", "--window"); start["launched"] != false {
			t.Fatalf("window attach relaunched QEMU: %+v", start)
		}
		status := run(true, "info", "0")
		pid, ok := status["window_pid"].(float64)
		if !ok || pid <= 0 || pid == float64(q.PID) || status["window"] != true || status["pid"] != float64(q.PID) ||
			(windowPID != 0 && pid != windowPID) {
			t.Fatalf("window attach: %+v, previous window PID %.0f", status, windowPID)
		}
		windowPID = pid
	}
	// Launch a game through the actual CLI. This is still the original
	// Next process and the already attached, independent window.
	played := run(true, "play", "0", "com.example.game/.Main")
	session, _ := played["game"].(map[string]any)
	app, _ := played["app"].(map[string]any)
	if played["launched"] != false || app["ok"] != true || session["window"] != "drawn" || session["end"] != nil {
		t.Fatalf("game launch: %+v", played)
	}
	if status := run(true, "info", "0"); status["pid"] != float64(q.PID) || status["window_pid"] != windowPID {
		t.Fatalf("game replaced the existing engine or window: %+v", status)
	}
	if _, err := os.Stat(filepath.Join(dir, "refresh")); !os.IsNotExist(err) {
		t.Fatalf("adoption synchronized the pending refresh target, stat: %v", err)
	}
	run(false, "delete", "0", "--yes")
	if stop := run(true, "stop", "0"); stop["method"] != "graceful" || stop["synced"] != true || stop["pid"] != float64(q.PID) {
		t.Fatalf("stop: %+v", stop)
	}
	if _, found := host.FindProcess(uint32(windowPID)); found {
		t.Fatal("instance stop left the window running")
	}
	if start := run(true, "start", "0", "--window"); start["launched"] != true {
		t.Fatal("windowed cold boot did not launch the engine")
	}
	boot := run(true, "info", "0")
	if boot["window"] != true || boot["window_pid"] == boot["pid"] || boot["window_pid"] == windowPID {
		t.Fatalf("wrong window after cold boot: %+v", boot)
	}
	run(true, "stop", "0")
	// Only a fixture lock remains, with no visible QEMU. Never infer that
	// the disk is safe to remove from an empty process snapshot alone.
	lock := filepath.Join(r.AvdHome(), root.AvdName(0)+".avd", "hardware-qemu.ini.lock")
	write(lock, []byte("unknown"))
	run(false, "delete", "0", "--yes")
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	run(true, "delete", "0", "--yes")
	run(true, "list")
}
