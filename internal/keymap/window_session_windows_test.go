package keymap

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

func pairNext(t *testing.T, r *root.Root) (map[string]any, *host.Process, *uint32) {
	t.Helper()
	if err := os.WriteFile(r.MetadataPath(), []byte(`{"instances":{"1":{"engine":"next"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	old := snapshotForKeymap
	t.Cleanup(func() { snapshotForKeymap = old })
	openKeymapWindow(t, r, 10, true)
	path := Path(r, 1)
	windowOnly := snapshotForKeymap(r, 1)
	window := windowOnly.processes[0]
	guest := host.Process{PID: 42, Created: 123, Name: "qemu-system-x86_64.exe"}
	rec, _ := windowrec.Read(r, 1)
	rec.KeymapSession, rec.QemuPID, rec.QemuCreated = "launch", guest.PID, guest.Created
	writeWindowRecord(t, r, 1, rec)
	epoch := uint32(2)
	snapshotForKeymap = func(*root.Root, int) keymapSnapshot {
		s := windowOnly
		s.processes = []host.Process{window, guest}
		s.nextQemu = func(p host.Process) (bool, bool) { return p.PID == guest.PID, false }
		s.findProcess = func(pid uint32) (host.Process, bool) {
			if pid == guest.PID {
				return guest, true
			}
			return window, pid == window.PID
		}
		s.windowProtocol = func(pid, v uint32) bool { return pid == window.PID && v == epoch }
		return s
	}
	b, err := os.ReadFile(path + ".capabilities.json")
	if err != nil {
		t.Fatal(err)
	}
	var receipt map[string]any
	if err := json.Unmarshal(b, &receipt); err != nil {
		t.Fatal(err)
	}
	return receipt, &guest, &epoch
}

func publishNext(t *testing.T, r *root.Root, receipt map[string]any, next string) Capabilities {
	path := Path(r, 1)
	t.Helper()
	receipt["windowSession"] = json.RawMessage(next)
	b, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".capabilities.json", b, 0600); err != nil {
		t.Fatal(err)
	}
	c, err := CapabilitiesFor(r, 1)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const loading = `{"version":1,"session":"launch","guestEpoch":2,"state":"loading"}`

func TestNextWindowSnapshot(t *testing.T) {
	const request = `{"session":"launch","guestEpoch":2}`
	r := keymapRoot(t)
	receipt, guest, epoch := pairNext(t, r)
	if err := write(t.Context(), Path(r, 1), escapeDocument()); err != nil {
		t.Fatal(err)
	}
	report := func(next string) Capabilities { return publishNext(t, r, receipt, next) }
	load := func(ok bool) {
		t.Helper()
		doc, err := WindowSnapshot(t.Context(), r, 1, strings.NewReader(request))
		if ok && (err != nil || !doc.Enabled || len(doc.Profiles) != 1 || !requiresGuestKey(doc.Profiles[0])) ||
			!ok && (errs.CodeOf(err) != errs.NotReady || len(doc.Profiles) != 0) {
			t.Fatalf("snapshot allowed=%t: %+v %v", ok, doc, err)
		}
	}
	if c, err := CapabilitiesFor(r, 1); err != nil || c.Source == "live" {
		t.Fatalf("paired HWND accepted a legacy report: %+v %v", c, err)
	}
	load(false)
	if c := report(loading); c.Runtime == nil || c.Runtime.State != "loading" {
		t.Fatalf("no handshake: %+v", c)
	}
	load(true)
	const active = `{"version":1,"session":"launch","guestEpoch":2,"state":"active","appliedRevision":7,"activeProfileId":"play"}`
	if c := report(active); c.Runtime == nil || *c.Runtime.AppliedRevision != 7 || c.Runtime.ActiveProfileID != "play" {
		t.Fatalf("missing applied state: %+v", c)
	}
	load(false)
	for _, bad := range []string{strings.Replace(loading, "launch", "previous", 1), strings.Replace(loading, "loading", "active", 1),
		strings.Replace(active, "active", "disabled", 1), strings.Replace(loading, `"version":1`, `"version":3`, 1)} {
		if c := report(bad); c.Source == "live" || c.Runtime != nil {
			t.Fatalf("accepted %s", bad)
		}
		load(false)
	}
	*epoch++
	if c := report(loading); c.Runtime != nil {
		t.Fatal("old epoch after pause")
	}
	load(false)
	*epoch--
	guest.Created++
	if c := report(loading); c.Runtime != nil {
		t.Fatal("old guest after restart")
	}
	load(false)
}
