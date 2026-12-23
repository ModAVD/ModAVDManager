//go:build darwin && cgo

package windowrec

import (
	"modavd/internal/displayproto"
	"modavd/internal/host"
	"modavd/internal/root"
)

// DecodeNext accepts v1 fields in any order, exactly once. The older
// Windows and Linux formats still use Read.
func DecodeNext(data []byte) (Record, bool) {
	var r Record
	if len(data) > 1024 || !displayproto.DecodeFields(data, map[string]any{
		"pid": &r.PID, "created": &r.Created, "engine": &r.Engine,
		"window_session_id": &r.WindowSessionID, "rendezvous": &r.Rendezvous,
		"launch_id": &r.LaunchID, "boot_id": &r.BootID, "state": &r.State,
		"protocol": &r.Protocol, "grant_request_id": &r.GrantRequestID,
		"qemu_pid": &r.QemuPID, "qemu_created": &r.QemuCreated,
	}) || r.PID == 0 || r.Created == 0 || r.Protocol != displayproto.Version || r.Engine != "next" ||
		r.QemuPID == 0 || r.QemuCreated == 0 || r.LaunchID == "" || r.BootID == "" ||
		!displayproto.ValidID(r.WindowSessionID) || !displayproto.ValidID(r.GrantRequestID) ||
		!displayproto.ValidRendezvous(r.Rendezvous) || (r.State != "pending" && r.State != "granted" && r.State != "active") {
		return Record{}, false
	}
	return r, true
}

// WriteNext publishes a private record and syncs the directory before
// allowing Commit. The caller serializes replacements per instance.
func WriteNext(r *root.Root, i int, rec Record) error {
	return host.WritePrivateJSON(Path(r, i), rec)
}
