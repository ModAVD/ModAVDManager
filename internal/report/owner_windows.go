package report

import (
	"unsafe"

	"golang.org/x/sys/windows"

	"modavd/internal/enginetmp"
)

// ProcessOwner reads the account and the elevation of pid from its token. PROCESS_QUERY_LIMITED_INFORMATION and
// TOKEN_QUERY are all it asks for; a process that refuses even that (another account's, the system's, an elevated one
// while this program is not) is Opened=false, which is the answer the report wants for an adb server that nobody could
// explain.
func (h *winHost) ProcessOwner(pid uint32) ProcessOwner {
	hp, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ProcessOwner{}
	}
	defer windows.CloseHandle(hp)
	out := ProcessOwner{Opened: true}
	var tok windows.Token
	if err := windows.OpenProcessToken(hp, windows.TOKEN_QUERY, &tok); err != nil {
		return out
	}
	defer tok.Close()
	if u, err := tok.GetTokenUser(); err == nil {
		out.Who = ownerKindOf(u.User.Sid)
	}
	var e struct{ IsElevated uint32 }
	var n uint32
	if err := windows.GetTokenInformation(tok, windows.TokenElevation, (*byte)(unsafe.Pointer(&e)),
		uint32(unsafe.Sizeof(e)), &n); err == nil {
		out.ElevationKnown, out.Elevated = true, e.IsElevated != 0
	}
	return out
}

// ownerKindOf compares sid with the account of this process. Only the comparison leaves the function: the name of
// another account is not looked up.
func ownerKindOf(sid *windows.SID) OwnerKind {
	for _, k := range []windows.WELL_KNOWN_SID_TYPE{windows.WinLocalSystemSid, windows.WinLocalServiceSid, windows.WinNetworkServiceSid} {
		if sid.IsWellKnown(k) {
			return OwnerSystem
		}
	}
	if self, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil && windows.EqualSid(self.User.Sid, sid) {
		return OwnerSelf
	}
	return OwnerOther
}

// FolderOwner and CheckEngineTemp only read the folder's owner and attributes.
func (h *winHost) FolderOwner(path string) (enginetmp.Owner, error) { return enginetmp.OwnerOf(path) }

func (h *winHost) CheckEngineTemp(path string) error { return enginetmp.Check(path) }
