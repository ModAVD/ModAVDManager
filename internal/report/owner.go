package report

import (
	"errors"

	"modavd/internal/enginetmp"
)

// OwnerKind is whose account a process runs under, compared with the account of the program writing the report.
type OwnerKind int

const (
	OwnerUnknown OwnerKind = iota // the token could not be read
	OwnerSelf                     // the same account as the report's own process
	OwnerSystem                   // SYSTEM, the local service or the network service
	OwnerOther                    // another account
)

// ProcessOwner is who runs a process and whether it is elevated, read from the process token. The name of another
// account is personal data and is never read into the report: only which of the kinds above it is.
type ProcessOwner struct {
	Opened         bool // false: the process could not be opened at all (another account's, the system's or an elevated one)
	Who            OwnerKind
	Elevated       bool
	ElevationKnown bool
}

// ProcessOwners is the optional part of a Host that tells who runs a process (Windows). A host without it adds no
// owner lines to the report.
type ProcessOwners interface {
	ProcessOwner(pid uint32) ProcessOwner
}

// text is the owner as the report says it. A server that cannot be opened is the case this exists for: the private adb
// server of ModAVD/ModAVD#662 had been started by another account's (or an elevated) process, loaded another adbkey
// and made every new-engine instance unauthorized.
func (o ProcessOwner) text() string {
	if !o.Opened {
		return "打不开进程（多半是别的账户、系统账户或管理员身份运行的）"
	}
	var who string
	switch o.Who {
	case OwnerSelf:
		who = "和本程序同一个账户"
	case OwnerSystem:
		who = "SYSTEM 或系统服务账户"
	case OwnerOther:
		who = "另一个账户"
	default:
		who = "账户读不到"
	}
	switch {
	case !o.ElevationKnown:
		return who + "，提权状态读不到"
	case o.Elevated:
		return who + "，已提权（管理员身份）"
	}
	return who + "，未提权"
}

// ownerText is "运行身份：…" for pid; ok=false when the host cannot tell (no line then).
func (c *collector) ownerText(pid uint32) (string, bool) {
	r, ok := c.h.(ProcessOwners)
	if !ok || pid == 0 {
		return "", false
	}
	return "运行身份：" + r.ProcessOwner(pid).text(), true
}

// ownerSelfLine says how the program writing this report runs, once, so the lines of the adb servers can be read against
// it ("another account" or "elevated" only matters next to this). Empty when the host cannot tell.
func (c *collector) ownerSelfLine(pid uint32) string {
	r, ok := c.h.(ProcessOwners)
	if !ok {
		return ""
	}
	o := r.ProcessOwner(pid)
	if !o.Opened || !o.ElevationKnown {
		return ""
	}
	if o.Elevated {
		return "本程序（生成这份问题包的程序）：已提权（管理员身份）"
	}
	return "本程序（生成这份问题包的程序）：未提权"
}

// FolderOwners is the optional part of a Host that tells whose a folder is and whether the new engine takes a
// temporary directory (Windows). A host without it adds no such lines to the report.
type FolderOwners interface {
	FolderOwner(path string) (enginetmp.Owner, error)
	CheckEngineTemp(path string) error
}

func folderOwnerText(o enginetmp.Owner) string {
	switch o {
	case enginetmp.OwnerSelf:
		return "当前账户"
	case enginetmp.OwnerDefault:
		return "当前账户新建文件时的默认所有者"
	case enginetmp.OwnerSystem:
		return "SYSTEM"
	case enginetmp.OwnerAdmins:
		return "管理员组"
	case enginetmp.OwnerInstaller:
		return "TrustedInstaller"
	}
	return "另一个账户，或已经不存在的账户"
}

// rootOwner says whose the root is, and where the new engine's temporary files go when it refuses the root
// (ModAVD/ModAVD#1071).
func (c *collector) rootOwner(tmp string) {
	h, ok := c.h.(FolderOwners)
	if !ok {
		return
	}
	if o, err := h.FolderOwner(c.root); err != nil {
		c.L("文件夹所有者：读不到（" + errText(err) + "）")
	} else {
		c.L("文件夹所有者：" + folderOwnerText(o))
	}
	err := h.CheckEngineTemp(tmp)
	if err == nil {
		return
	}
	why := errText(err)
	if p, ok := errors.AsType[*enginetmp.Problem](err); ok {
		why = p.Path + " 的所有者是" + folderOwnerText(p.Owner)
		if p.Link {
			why = p.Path + " 是链接"
		}
	}
	c.L("  新引擎不能在这个目录下放临时文件（" + why + "），开机时改用当前账户的 AppData 文件夹。")
}
