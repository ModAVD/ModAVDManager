// Package remotemodule is the manager's side of the remote access module (远程访问模块): a program that is not part of ModAVD,
// that the user has built from its source and imported. Nothing here reaches beyond this computer, and without an imported
// file nothing here runs.
//
// The manager starts the module, and only talks to it through the three pipes the process is given:
//
//   - standard input and output carry one HTTP/2 connection (without TLS) on which the module is the client: every request
//     of a phone is handed on as a request there. No port is opened for it, so no other program can take the module's place.
//   - on standard error the module says how it is, one JSON object a line (Status).
//
// What a phone may do is decided by the manager (internal/phone), never by the module.
package remotemodule

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"modavd/internal/errs"
)

const (
	// Interface is the version of everything a module has to know about the manager: the arguments, the pipes, Status and
	// the headers.
	Interface = 1
	// WayHeader and PeerHeader are set by the module on every request: the way it came (WayMesh, WayPublic), and the address
	// and port of who sent it.
	WayHeader  = "Modavd-Way"
	PeerHeader = "Modavd-Peer"
	// WayMesh is a private network of the user's own devices, WayPublic the internet.
	WayMesh   = "mesh"
	WayPublic = "public"

	// MaxFile is the largest file that is taken for a module.
	MaxFile  = 200 << 20
	fileName = "modavd-remote.exe"
)

// Status is one line of what the module says about itself.
type Status struct {
	State  string `json:"state"`            // starting, ready or failed
	Reason string `json:"reason,omitempty"` // why it is not ready: one of Reasons
	Ways   []Way  `json:"ways,omitempty"`   // how it can be reached now
	Public bool   `json:"public,omitempty"` // its own settings allow WayPublic
}

// Way is one address of the module.
type Way struct {
	Kind string `json:"kind"`
	URL  string `json:"url"` // scheme and host, nothing behind it
}

// Reasons are what a module may give as Status.Reason; anything else counts as failed.
var Reasons = map[string]bool{
	"setup":     true, // the user has to set it up first, as its own guide says
	"expired":   true, // it was set up, but has to be set up again
	"offline":   true, // no connection
	"in_use":    true, // another copy of it is running
	"no_public": true, // WayPublic cannot be opened
}

// mark is in the file of every module: what it is, which interface it speaks and its own version. It is read without
// running the file.
var mark = regexp.MustCompile(`MODAVD-REMOTE-MODULE interface=([0-9]{1,4}) version=([0-9A-Za-z.+-]{1,32});`)

// Info is what a file says it is.
type Info struct {
	Version string
	Sum     string // hex SHA-256
}

// Inspect says whether the file at path is a module this manager can use. It does not run it.
func Inspect(path string) (Info, error) {
	data, err := readFile(path)
	if err != nil {
		return Info{}, err
	}
	none := errs.New(errs.InvalidArgument, "所选文件不是远程访问模块")
	f, err := pe.NewFile(bytes.NewReader(data))
	if err != nil {
		return Info{}, none
	}
	found := mark.FindAllSubmatch(data, -1)
	if len(found) == 0 {
		return Info{}, none
	}
	for _, m := range found[1:] {
		if !bytes.Equal(m[0], found[0][0]) {
			return Info{}, none
		}
	}
	if f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || f.Characteristics&pe.IMAGE_FILE_DLL != 0 {
		return Info{}, errs.New(errs.InvalidArgument, "此模块不适用于 64 位（x64）Windows")
	}
	if v, _ := strconv.Atoi(string(found[0][1])); v != Interface {
		return Info{}, errs.Newf(errs.InvalidArgument, "此模块的接口版本是 %d，当前管理器需要 %d", v, Interface).WithAdvice("请使用适用于当前管理器的源码重新构建")
	}
	sum := sha256.Sum256(data)
	return Info{Version: string(found[0][2]), Sum: hex.EncodeToString(sum[:])}, nil
}

func readFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法读取所选的远程访问模块").WithOutput(err.Error())
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxFile+1))
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法读取所选的远程访问模块").WithOutput(err.Error())
	}
	if len(data) > MaxFile {
		return nil, errs.New(errs.InvalidArgument, "所选文件不是远程访问模块")
	}
	return data, nil
}

// Path is where the imported file of the settings folder dir is. The folder has nothing else in it.
func Path(dir string) string { return filepath.Join(dir, fileName) }

// Install puts the file at from into dir, in the place of the one that is there. It must not be running.
func Install(from, dir string) (Info, error) {
	info, err := Inspect(from)
	if err != nil {
		return Info{}, err
	}
	fail := func(err error) (Info, error) {
		return Info{}, errs.Wrap(errs.Internal, err, "无法保存远程访问模块").WithOutput(err.Error())
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail(err)
	}
	tmp := Path(dir) + ".new"
	defer os.Remove(tmp)
	if err := copyFile(from, tmp); err != nil {
		return fail(err)
	}
	// what lies there now is what has been looked at
	if again, err := Inspect(tmp); err != nil {
		return Info{}, err
	} else if again != info {
		return fail(errors.New("the file has changed"))
	}
	if err := os.Rename(tmp, Path(dir)); err != nil {
		return fail(err)
	}
	return info, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// Remove deletes the imported file and its folder.
func Remove(dir string) error {
	err := os.Remove(Path(dir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errs.Wrap(errs.Internal, err, "无法删除远程访问模块").WithOutput(err.Error())
	}
	os.Remove(dir)
	return nil
}

// ErrChanged: the file is not the one that was imported.
var ErrChanged = errors.New("the module's file has changed")

// check: f has the content that was imported.
func check(f io.Reader, sum string) error {
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != sum {
		return ErrChanged
	}
	return nil
}

// Verify: the imported file is there, and still the same.
func Verify(dir, sum string) error {
	f, err := os.Open(Path(dir))
	if errors.Is(err, os.ErrNotExist) {
		return ErrChanged
	} else if err != nil {
		return err
	}
	defer f.Close()
	return check(f, sum)
}
