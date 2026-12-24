package remotemodule

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"modavd/internal/win"
)

// leaveTime: how long a module may take to end by itself once its input is closed.
const leaveTime = 2 * time.Second

// Start runs the imported module of dir, provided it is still the file with this sum. public: the user allows WayPublic. The
// process ends with this one, whatever way that ends.
func Start(dir, sum string, public bool) (*Process, error) {
	path, err := filepath.Abs(Path(dir))
	if err != nil {
		return nil, err
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// Nobody can write to it, put another file in its place or delete it between the check and the end of the process.
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return nil, ErrChanged
	} else if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(h), path)
	if err := check(file, sum); err != nil {
		file.Close()
		return nil, err
	}

	var open []*os.File
	closeAll := func(files ...*os.File) {
		for _, f := range files {
			f.Close()
		}
	}
	pipe := func() (r, w *os.File) {
		if err == nil {
			if r, w, err = os.Pipe(); err == nil {
				open = append(open, r, w)
			}
		}
		return r, w
	}
	inR, inW := pipe()
	outR, outW := pipe()
	errR, errW := pipe()
	if err != nil {
		closeAll(append(open, file)...)
		return nil, err
	}
	args := []string{"serve", "--interface", strconv.Itoa(Interface)}
	if public {
		args = append(args, "--public")
	}
	child, err := win.StartBound(path, args, [3]*os.File{inR, outW, errW})
	if err != nil {
		closeAll(append(open, file)...)
		return nil, err
	}
	closeAll(inR, outW, errW)

	p := &Process{Status: errR, Done: make(chan struct{}), files: []io.Closer{outR, errR}}
	go func() {
		child.Wait()
		file.Close()
		inW.Close()
		close(p.Done)
	}()
	p.stop = func() {
		go inW.Close() // the module's sign to end; it may have to wait for a write that is on its way
		t := time.NewTimer(leaveTime)
		defer t.Stop()
		select {
		case <-p.Done:
		case <-t.C:
			child.Kill()
		}
	}
	p.Conn = &pipes{in: outR, out: inW, end: func() { go p.Stop() }}
	return p, nil
}
