//go:build darwin && cgo

package macos

/*
#include <sys/types.h>
#include <sys/sysctl.h>
#include <stdint.h>
#include <stdlib.h>
#include <errno.h>

static int diagnostic_number(const char *name, uint64_t *value) {
    uint64_t raw = 0;
    size_t size = sizeof(raw);
    if (sysctlbyname(name, &raw, &size, NULL, 0) != 0) return errno;
    if (size != sizeof(uint32_t) && size != sizeof(uint64_t)) return EINVAL;
    *value = raw;
    return 0;
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"modavd/internal/errs"
	"modavd/internal/posix"
	"unsafe"
)

// SystemNumber reads one non-identifying numeric sysctl. Callers select fixed
// names for CPU counts, physical memory and Hypervisor.framework support.
func SystemNumber(name string) (uint64, error) {
	key := C.CString(name)
	defer C.free(unsafe.Pointer(key))
	var value C.uint64_t
	if code := C.diagnostic_number(key, &value); code != 0 {
		return 0, fmt.Errorf("读取 %s: %w", name, syscall.Errno(code))
	}
	return uint64(value), nil
}

// SystemString is used only for the CPU model and Darwin build, never the host
// name, hardware serial number, UUID or network configuration.
func SystemString(name string) (string, error) { return syscall.Sysctl(name) }

// CopyClipboard sends UTF-8 through stdin, so neither the text nor its secrets
// can appear in a process argument list. It is called only on user request.
func CopyClipboard(text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/pbcopy")
	cmd.Stdin = strings.NewReader(text)
	cmd.Env = append(os.Environ(), "LANG=en_US.UTF-8", "LC_CTYPE=UTF-8")
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return errs.Wrap(errs.Internal, err, "未能复制到剪贴板").WithOutput(err.Error())
	}
	return nil
}

// RevealInFinder selects one completed diagnostic archive without a shell.
func RevealInFinder(path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("问题包不存在或不是常规文件")
	}
	result, err := posix.RunDiagnostic(context.Background(), "/usr/bin/open", []string{"-R", path}, 5*time.Second)
	if err == nil && (result.TimedOut || result.ExitCode != 0) {
		err = errors.New("Finder 未能显示问题包")
	}
	return err
}
