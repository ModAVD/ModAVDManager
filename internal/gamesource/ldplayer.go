// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"modavd/internal/adb"
	"modavd/internal/errs"
	"modavd/internal/host"
)

// ldRecord is what the registry holds for one LDPlayer version (empty when it holds nothing).
type ldRecord struct{ version, dir, data string }

// ldInstallationsOf lists the registered installations in the order of records. The default folder on the system
// drive is only a guess for an install that left no registry record: any local user may create it, so it is used
// when no record exists at all, and never next to one.
func ldInstallationsOf(records []ldRecord, systemDrive string) []installation {
	var result []installation
	registered := false
	for _, r := range records {
		if r.dir == "" {
			continue
		}
		registered = true
		if !filepath.IsAbs(r.dir) {
			continue
		}
		vms := filepath.Join(r.dir, "vms")
		if filepath.IsAbs(r.data) {
			vms = r.data
		}
		i := installation{kind: "ldplayer", exe: filepath.Join(r.dir, "ldconsole.exe"), data: vms, edition: "LDPlayer " + r.version}
		result = append(result, i.withLongID())
	}
	if registered {
		return result
	}
	for _, r := range records {
		base := filepath.Join(systemDrive+`\`, "leidian", "LDPlayer"+r.version)
		if filepath.IsAbs(base) {
			i := installation{kind: "ldplayer", exe: filepath.Join(base, "ldconsole.exe"), data: filepath.Join(base, "vms"), edition: "LDPlayer " + r.version}
			result = append(result, i.withLongID())
		}
	}
	return result
}

// list2 is ANSI on Windows. Names can contain commas; the optional final fields are width, height and DPI.
var ldRow = regexp.MustCompile(`^(\d+),(.+?),-?\d+,-?\d+,([0-9]),(-?\d+),(-?\d+)(?:,\d+,\d+,\d+)?$`)

func parseLDPlayers(out []byte) ([]Player, error) {
	var list []Player
	for line := range strings.SplitSeq(strings.TrimSpace(adb.DecodeOutput(out)), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		f := ldRow.FindStringSubmatch(line)
		if f == nil {
			return nil, errs.New(errs.Internal, "无法识别雷电模拟器返回的实例列表").WithOutput("list2: unrecognized row, bytes=" + strconv.Itoa(len(line)))
		}
		index, err := strconv.Atoi(f[1])
		if err != nil {
			return nil, err
		}
		pid, err := strconv.ParseInt(f[5], 10, 32)
		if err != nil {
			return nil, err
		}
		list = append(list, Player{
			Source: Source{Kind: "ldplayer", Index: index}, Name: f[2],
			Running: pid > 0 || (f[4] != "-1" && f[4] != "0"), Ready: f[3] == "1",
			enginePID: uint32(max(pid, 0)),
		})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Index < list[j].Index })
	return list, nil
}

const (
	ldPlayer14Edition   = "LDPlayer 14"
	ldNATExecutable     = "VBoxNetNAT.exe"
	ldEngineExecutable  = "Ld9BoxHeadless.exe"
	ldServiceExecutable = "Ld9BoxSVC.exe"
)

// ldPortHost reads the process facts behind the ownership checks. Tests replace it
// with fixture processes; production always uses the host snapshot.
type ldPortHost struct {
	listenerPID func(int) (uint32, bool, error)
	findProcess func(uint32) (host.Process, bool)
	imagePath   func(host.Process) (string, error)
	commandLine func(host.Process) ([]string, error)
	alive       func(host.Process) bool
}

var ldSystemPortHost = ldPortHost{
	listenerPID: host.ListenerPID,
	findProcess: host.FindProcess,
	imagePath:   func(p host.Process) (string, error) { return p.ImagePath() },
	commandLine: func(p host.Process) ([]string, error) { return p.CommandLine() },
	alive:       func(p host.Process) bool { return p.Alive() },
}

// VBox.log records the active NAT rule, including overrides. Check the listener
// belongs to this instance's VM before exposing the port to adb.
func ldPort(data string, p Player) int {
	return ldPortWith(data, p, ldSystemPortHost)
}

func ldPortWith(data string, p Player, h ldPortHost) int {
	if p.enginePID == 0 {
		return 0
	}
	candidate := 0
	f, err := os.Open(filepath.Join(data, "leidian"+strconv.Itoa(p.Index), "Logs", "VBox.log"))
	if err == nil {
		candidate = ldForwardedPort(f)
		f.Close()
	}
	if candidate == 0 {
		candidate = 5555 + 2*p.Index
	}
	if candidate <= 0 || candidate > 65535 {
		return 0
	}
	pid, ok, err := h.listenerPID(candidate)
	if err != nil || !ok || pid == 0 {
		return 0
	}
	// The built-in NAT is hosted by the engine itself. Keep that original path
	// independent of the newer helper topology.
	if pid == p.enginePID {
		return candidate
	}
	if ldNATOwnsPort(data, candidate, p, pid, h) {
		return candidate
	}
	return 0
}

// ldNATOwnsPort accepts the listener of an LDPlayer 14 newNat instance only
// when its separate VBoxNetNAT.exe helper is provably the VM's sibling. Every
// unreadable, missing or ambiguous field rejects the listener.
func ldNATOwnsPort(data string, port int, p Player, listener uint32, h ldPortHost) bool {
	if p.Edition != ldPlayer14Edition || p.Index < 0 || p.enginePID == 0 || listener == 0 || listener == p.enginePID {
		return false
	}
	wantNetwork := "LdNatNetwork" + strconv.Itoa(p.Index)
	if !ldLogUsesNATNetwork(data, p, wantNetwork) {
		return false
	}

	helper, ok := h.findProcess(listener)
	if !ok || helper.PID != listener || helper.Created == 0 || helper.Name != ldNATExecutable || !h.alive(helper) {
		return false
	}
	engine, ok := h.findProcess(p.enginePID)
	if !ok || engine.PID != p.enginePID || engine.Created == 0 || engine.Name != ldEngineExecutable || !h.alive(engine) {
		return false
	}
	if helper.PPID == 0 || engine.PPID != helper.PPID || helper.PPID == listener || helper.PPID == p.enginePID {
		return false
	}
	service, ok := h.findProcess(helper.PPID)
	if !ok || service.PID != helper.PPID || service.Created == 0 || service.Name != ldServiceExecutable || !h.alive(service) {
		return false
	}
	if service.Created > helper.Created || service.Created > engine.Created {
		return false
	}

	helperImage, ok := ldProcessImage(helper, ldNATExecutable, h.imagePath)
	if !ok {
		return false
	}
	engineImage, ok := ldProcessImage(engine, ldEngineExecutable, h.imagePath)
	if !ok {
		return false
	}
	serviceImage, ok := ldProcessImage(service, ldServiceExecutable, h.imagePath)
	if !ok {
		return false
	}
	dir := filepath.Dir(helperImage)
	if !strings.EqualFold(dir, filepath.Dir(engineImage)) || !strings.EqualFold(dir, filepath.Dir(serviceImage)) {
		return false
	}

	args, err := h.commandLine(helper)
	if err != nil || len(args) == 0 || !filepath.IsAbs(args[0]) || !strings.EqualFold(filepath.Clean(args[0]), helperImage) {
		return false
	}
	network, ok := ldNetworkArgument(args[1:])
	if !ok || network != wantNetwork {
		return false
	}

	// The helper and service must still be the same live processes, and the port
	// must still have the listener validated above, after all of the reads.
	owner, up, err := h.listenerPID(port)
	if err != nil || !up || owner != listener || !h.alive(helper) || !h.alive(engine) || !h.alive(service) {
		return false
	}
	return true
}

func ldProcessImage(p host.Process, want string, read func(host.Process) (string, error)) (string, bool) {
	path, err := read(p)
	if err != nil {
		return "", false
	}
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Base(path), want) {
		return "", false
	}
	return path, true
}

// ldNetworkArgument reads the separate --network VALUE form emitted by
// VBoxNetNAT.exe. It deliberately rejects --network=VALUE and repeated options.
func ldNetworkArgument(args []string) (string, bool) {
	network, found := "", false
	for i := 0; i < len(args); i++ {
		if args[i] != "--network" {
			continue
		}
		if found || i+1 >= len(args) {
			return "", false
		}
		network, found = args[i+1], true
		i++
	}
	return network, found
}

func ldLogUsesNATNetwork(data string, p Player, want string) bool {
	f, err := os.Open(filepath.Join(data, "leidian"+strconv.Itoa(p.Index), "Logs", "VBox.log"))
	if err != nil {
		return false
	}
	ok := ldNATNetworkLog(f, want)
	err = f.Close()
	return ok && err == nil
}

const (
	ldLogOtherSection = iota
	ldLogDriverSection
	ldLogNetworkSection
)

// ldNATNetworkLog proves both halves of the separate NAT helper configuration
// from the VM's VBox.log: virtio-net/0/LUN#0 uses the IntNet driver and its
// Config sub-section selects exactly want. Runtime summary lines are not proof.
func ldNATNetworkLog(r io.Reader, want string) bool {
	if want == "" {
		return false
	}
	limited := &io.LimitedReader{R: r, N: 4<<20 + 1}
	scanner := bufio.NewScanner(limited)
	section := ldLogOtherSection
	seenDriver, seenNetwork := false, false
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		if strings.HasPrefix(fields[1], "[") && strings.HasSuffix(fields[1], "]") {
			switch fields[1] {
			case "[/Devices/virtio-net/0/LUN#0/]":
				section = ldLogDriverSection
			case "[/Devices/virtio-net/0/LUN#0/Config/]":
				section = ldLogNetworkSection
			default:
				section = ldLogOtherSection
			}
			continue
		}
		if section == ldLogOtherSection {
			continue
		}
		key := fields[1]
		if !((section == ldLogDriverSection && key == "Driver") || (section == ldLogNetworkSection && key == "Network")) {
			continue
		}
		if len(fields) < 5 || fields[2] != "<string>" || fields[3] != "=" {
			return false
		}
		if section == ldLogDriverSection {
			if seenDriver || fields[4] != strconv.Quote("IntNet") {
				return false
			}
			seenDriver = true
			continue
		}
		if seenNetwork || fields[4] != strconv.Quote(want) {
			return false
		}
		seenNetwork = true
	}
	if scanner.Err() != nil || limited.N <= 0 {
		return false
	}
	return seenDriver && seenNetwork
}

func ldForwardedPort(r io.Reader) int {
	scan := bufio.NewScanner(io.LimitReader(r, 4<<20))
	inRule, named := false, false
	port := 0
	for scan.Scan() {
		line := scan.Text()
		if strings.Contains(line, "[/Devices/") {
			if inRule && named && port > 0 {
				return port
			}
			inRule = strings.Contains(line, "/PortForwarding/")
			named = false
			port = 0
			continue
		}
		if !inRule {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 5 || f[3] != "=" {
			continue
		}
		switch f[1] {
		case "HostPort":
			n, e := strconv.ParseUint(f[4], 0, 16)
			if e == nil {
				port = int(n)
			}
		case "Name":
			named = f[4] == `"adb"`
		}
	}
	if inRule && named {
		return port
	}
	return 0
}
