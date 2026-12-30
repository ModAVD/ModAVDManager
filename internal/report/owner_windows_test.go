package report

import (
	"os"
	"strings"
	"testing"

	"modavd/internal/enginetmp"
)

// This test process: opened, the same account as itself, elevation read. Pid 0 (the idle process) and a pid that is no
// process cannot be opened.
func TestWinHostProcessOwner(t *testing.T) {
	h := &winHost{}
	me := h.ProcessOwner(uint32(os.Getpid()))
	if !me.Opened || me.Who != OwnerSelf || !me.ElevationKnown {
		t.Errorf("own process: %+v", me)
	}
	if o := h.ProcessOwner(0); o.Opened {
		t.Errorf("pid 0 opened: %+v", o)
	}
	if o := h.ProcessOwner(0xFFFFFFF0); o.Opened {
		t.Errorf("a pid that does not exist opened: %+v", o)
	}
}

type folderHost struct {
	Host
	owner enginetmp.Owner
	err   error
}

func (h folderHost) FolderOwner(string) (enginetmp.Owner, error) { return h.owner, nil }
func (h folderHost) CheckEngineTemp(string) error                { return h.err }

func TestRootOwner(t *testing.T) {
	const moved = "开机时改用当前账户的 AppData 文件夹"
	for _, tc := range []struct {
		host folderHost
		want string
		move bool
	}{
		{folderHost{owner: enginetmp.OwnerSelf}, "文件夹所有者：当前账户", false},
		{folderHost{owner: enginetmp.OwnerAdmins}, "文件夹所有者：管理员组", false},
		{folderHost{owner: enginetmp.OwnerOther, err: &enginetmp.Problem{Path: `D:\r`, Owner: enginetmp.OwnerOther}}, `D:\r 的所有者是另一个账户`, true},
		{folderHost{owner: enginetmp.OwnerSelf, err: &enginetmp.Problem{Path: `D:\r`, Link: true}}, `D:\r 是链接`, true},
	} {
		c := &collector{h: tc.host, root: `D:\r`}
		c.rootOwner(`D:\r\runtime\next\tmp`)
		got := strings.Join(c.lines, "\n")
		if !strings.Contains(got, tc.want) || strings.Contains(got, moved) != tc.move {
			t.Errorf("%+v: %s", tc.host, got)
		}
	}
	// The real host knows a folder this process has made.
	dir := t.TempDir()
	h := &winHost{}
	if o, err := h.FolderOwner(dir); err != nil || (o != enginetmp.OwnerSelf && o != enginetmp.OwnerDefault) {
		t.Errorf("own folder: %v, %v", o, err)
	}
	if err := h.CheckEngineTemp(dir); err != nil {
		t.Error(err)
	}
}
