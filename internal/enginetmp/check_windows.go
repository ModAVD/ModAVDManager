package enginetmp

import (
	"errors"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Check applies the engine's rules to path and every folder above it except the drive root. A folder that does not
// exist yet passes: this process will own it.
func Check(path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	vol := filepath.VolumeName(path) + `\`
	cur := vol
	parts := strings.Split(strings.TrimPrefix(path, vol), `\`)
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		p, err := windows.UTF16PtrFromString(cur)
		if err != nil {
			return err
		}
		attrs, err := windows.GetFileAttributes(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return &fs.PathError{Op: "GetFileAttributes", Path: cur, Err: err}
		}
		if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return &Problem{Path: cur, Link: true}
		}
		owner, err := OwnerOf(cur)
		if err != nil {
			return &fs.PathError{Op: "GetNamedSecurityInfo", Path: cur, Err: err}
		}
		switch owner {
		case OwnerSelf, OwnerDefault, OwnerSystem:
			continue
		case OwnerAdmins, OwnerInstaller:
			// Trusted above the directory, not for the directory itself.
			if i < len(parts)-1 {
				continue
			}
		}
		return &Problem{Path: cur, Owner: owner}
	}
	return nil
}

// OwnerOf reads whose path is.
func OwnerOf(path string) (Owner, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return OwnerUnknown, err
	}
	sid, _, err := sd.Owner()
	if err != nil {
		return OwnerUnknown, err
	}
	if sid == nil {
		return OwnerOther, nil
	}
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return OwnerUnknown, err
	}
	if sid.Equals(user.User.Sid) {
		return OwnerSelf, nil
	}
	if sid.IsWellKnown(windows.WinLocalSystemSid) {
		return OwnerSystem, nil
	}
	def, err := defaultOwner(token)
	if err != nil {
		return OwnerUnknown, err
	}
	switch {
	case sid.Equals(def):
		return OwnerDefault, nil
	case sid.IsWellKnown(windows.WinBuiltinAdministratorsSid):
		return OwnerAdmins, nil
	case sid.String() == trustedInstaller:
		return OwnerInstaller, nil
	}
	return OwnerOther, nil
}

const trustedInstaller = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"

// defaultOwner is the token's TokenOwner: the Administrators group for an elevated administrator on many PCs.
// golang.org/x/sys/windows has no wrapper for it.
func defaultOwner(token windows.Token) (*windows.SID, error) {
	// TOKEN_OWNER is a pointer to the SID, which follows it in the same buffer.
	buf := make([]uintptr, 16)
	var n uint32
	if err := windows.GetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&buf[0])),
		uint32(len(buf))*uint32(unsafe.Sizeof(buf[0])), &n); err != nil {
		return nil, err
	}
	sid, err := (*(**windows.SID)(unsafe.Pointer(&buf[0]))).Copy()
	runtime.KeepAlive(buf)
	return sid, err
}
