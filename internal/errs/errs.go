// Package errs is the error type every modavd package returns to the CLI and MCP layers. The Code is part of the
// machine-readable contract (`--json` prints it as error.code, MCP tool errors carry it), the Message is Chinese text
// for the user, the Advice says what to do about it.
package errs

import (
	"errors"
	"fmt"
	"maps"
	"strings"
)

const (
	Usage              = "usage"               // bad command line or tool arguments
	InvalidArgument    = "invalid_argument"    // a value out of range (memory, cpu, fps, index ...)
	NotFound           = "not_found"           // the instance does not exist
	AlreadyExists      = "already_exists"      // the instance already exists
	NotReady           = "not_ready"           // the root is incomplete: components missing, emulator not ours / too old
	PrecheckFailed     = "precheck_failed"     // a blocking check before boot failed (acceleration, disk ...)
	Busy               = "busy"                // the instance is running, or another modavd holds its lock
	PortConflict       = "port_conflict"       // a port we need is taken by some other program
	Timeout            = "timeout"             // boot or shutdown did not finish in time
	LaunchFailed       = "launch_failed"       // emulator.exe exited, or qemu went away while booting
	InsufficientMemory = "insufficient_memory" // the emulator exited because the host could not give it the instance's memory
	MetadataUnreadable = "metadata_unreadable" // mas-avd.json exists but cannot be read; never overwritten then
	Unsupported        = "unsupported"         // not possible on this instance / host
	Canceled           = "canceled"            // the caller canceled (Ctrl+C, MCP notifications/cancelled)
	UpdateUnavailable  = "update_unavailable"  // update: the update source cannot be asked now (offline, rate limited, HTTP error)
	UpdateRejected     = "update_rejected"     // update: a download failed its checks (size, hash, contents)
	Internal           = "internal"            // anything else
	NotImplemented     = "not_implemented"
)

// Codes of components fetch.
const (
	LicenseDeclined       = "license_declined"       // the Android SDK license was not accepted; nothing downloaded
	ComponentsUnavailable = "components_unavailable" // no mirror delivered the license or a component (offline, HTTP error, timeout, size)
	ComponentsRejected    = "components_rejected"    // a download failed its checks (SHA-1 on every mirror; files, pins, version unpacked)
)

// Codes of start --launch: the instance booted, the app could not be opened (StartResult.App).
const (
	AppNotInstalled = "app_not_installed" // the package is not installed in the instance
	AppLaunchFailed = "app_launch_failed" // no launcher activity, or am start refused
)

// Code of the per-app proxy (modavd proxy).
const (
	ProxyUnavailable = "proxy_unavailable" // the proxy does not answer, or not as SOCKS5 / HTTP; none set on the host for auto
)

// Keys of Error.Details.
const (
	BootDiagDir               = "boot_diag_dir"      // where a failed boot's guest state was saved (logs\<instance>-<time>-bootfail)
	BridgeRecovery            = "bridge_recovery"    // an execution bridge backup remains available
	InstallerOverlayBackupDir = "overlay_backup_dir" // where InstallerX offline recovery moved system overlays
	Reason                    = "reason"             // busy: running, locked, starting, stopping, window_mismatch, port_in_use, port_other_root; start: HypervisorAccessDenied, GraphicsDriverTooOld, GraphicsCardTooOld, AdbUnavailable; proxy_unavailable: proxy_auth
	Lock                      = "lock"               // the lock category when Reason is locked
	InstanceStatus            = "instance_status"    // a lifecycle status, not_found, or unknown
	QemuRunning               = "qemu_running"       // true, false, or unknown
	InstanceExists            = "instance_exists"    // files or metadata currently occupy the index; not ownership by this call
	RemovedComponents         = "removed_components" // comma-separated IDs removed before a legacy cleanup failed
	FailedComponent           = "failed_component"   // ID at which legacy cleanup stopped
	MissingComponents         = "missing_components" // comma-separated component IDs a not_ready error found missing (system-image, emulator)
)

// GraphicsDriverTooOld is the Reason of a start (launch_failed) the engine refused over the graphics driver, with
// GraphicsCard, DriverCurrent ("526.47", "" where only the engine's own number is known) and DriverRequired.
// GraphicsCardTooOld is the same for a card none of whose drivers is new enough; DriverRequired is "".
const (
	GraphicsDriverTooOld = "graphics_driver_too_old"
	GraphicsCardTooOld   = "graphics_card_too_old"
	GraphicsCard         = "graphics_card"
	DriverCurrent        = "driver_current"
	DriverRequired       = "driver_required"
)

// HypervisorAccessDenied is the Reason of a start (launch_failed, or timeout) whose emulator log says Windows refused
// to create the virtual machine with access denied (WHPX hr=80070005, ModAVD/ModAVD#301): seen while a game with
// kernel anti-cheat runs; it works again once that game has quit. A caller can show the advice and try again later.
const HypervisorAccessDenied = "hypervisor_access_denied"

// AdbUnavailable is the Reason of a start (timeout) whose Android has booted and runs while adb does not reach it, for an
// instance whose state is known without adb (InstanceInfo.adb_unavailable).
const AdbUnavailable = "adb_unavailable"

// Boot-count sub-codes attached with WithBootResult (ModAVD/ModAVD#798). They refine LaunchFailed and PrecheckFailed
// in usage reporting without changing public Error.Code or Error.Details. A boot the engine refused over the graphics
// driver or card is counted under its Reason (GraphicsDriverTooOld, GraphicsCardTooOld), and one whose exit code says
// it crashed as BootResultEmulatorCrashedBeforeBoot; BootResultEmulatorExitedBeforeBoot is every other exit.
const (
	BootResultLaunchSpawnFailed         = "launch_spawn_failed"
	BootResultEmulatorCrashedBeforeBoot = "emulator_crashed_before_boot"
	BootResultEmulatorExitedBeforeBoot  = "emulator_exited_before_boot"
	BootResultEmulatorExitedDuringSetup = "emulator_exited_during_setup"
	BootResultKernelSUSetupFailed       = "kernelsu_setup_failed"

	BootResultPrecheckPath           = "precheck_path"
	BootResultPrecheckAcceleration   = "precheck_acceleration"
	BootResultPrecheckDisk           = "precheck_disk"
	BootResultPrecheckDataEncryption = "precheck_data_encryption"
	BootResultPrecheckDiskBacking    = "precheck_disk_backing"
)

type Error struct {
	Code    string
	Message string
	Advice  string
	Output  string // Raw diagnostics, excluded from Error().
	// Details are machine-readable facts besides the message (BootDiagDir ...): --json's error.details, the manager
	// API's, MCP's error text. Read them with DetailsOf, which also finds those of the errors this one wraps.
	Details map[string]string
	Cause   error
	// bootResult refines Code for monthly usage reporting (internal/bootcount) only; it is never exposed in JSON.
	bootResult string
}

func (e *Error) Error() string {
	if e.Advice != "" {
		return e.Message + "。" + e.Advice
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Cause }

func New(code, message string) *Error { return &Error{Code: code, Message: message} }

func Newf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Wrap keeps err as the cause; the message is shown, the cause only in debug output.
func Wrap(code string, err error, message string) *Error {
	if code == Internal && CodeOf(err) == Unsupported {
		code = Unsupported
	}
	return &Error{Code: code, Message: message, Cause: err}
}

func (e *Error) WithAdvice(advice string) *Error {
	e.Advice = advice
	return e
}

// WithOutput attaches diagnostics to this error before wrapping.
func (e *Error) WithOutput(output string) *Error {
	e.Output = output
	return e
}

// OutputOf joins non-empty outputs with newlines, outermost first,
// visiting errors.Join branches from left to right like DetailsOf.
func OutputOf(err error) string {
	var parts []string
	walk(err, func(e *Error) {
		if e.Output != "" {
			parts = append(parts, e.Output)
		}
	})
	return strings.Join(parts, "\n")
}

// LogText includes raw output for diagnostic sinks only.
func LogText(err error) string {
	if err == nil {
		return ""
	}
	text := As(err).Error()
	if out := OutputOf(err); out != "" {
		text += "\n" + out
	}
	return text
}

// WrapCause is Wrap for a message that ends in the cause: format's last verb is a %s for it. An *Error in err says it
// in words; any other error is not for people, so the message says the cause is not known and err goes to the output.
func WrapCause(code string, err error, format string, args ...any) *Error {
	var cause *Error
	if errors.As(err, &cause) && cause != nil && cause.Message != "" {
		e := Wrap(code, err, fmt.Sprintf(format, append(args, cause.Message)...))
		e.Advice = cause.Advice
		return e
	}
	return Wrap(code, err, fmt.Sprintf(format, append(args, "没能识别原因")...)).WithOutput(err.Error())
}

// WithDetail is a copy of As(err) with the detail key set (err itself is left as it is).
func WithDetail(err error, key, value string) *Error {
	return WithDetails(err, map[string]string{key: value})
}

// WithDetails copies As(err) and its details, then sets details. Wrapped details remain available to DetailsOf.
func WithDetails(err error, details map[string]string) *Error {
	e := *As(err)
	d := make(map[string]string, len(e.Details)+len(details))
	maps.Copy(d, e.Details)
	maps.Copy(d, details)
	e.Details = d
	return &e
}

// WithBootResult copies As(err) with an internal boot-count sub-code (err itself is left unchanged).
// Public Code and Details are not modified.
func WithBootResult(err error, result string) *Error {
	if err == nil {
		return nil
	}
	e := *As(err)
	e.bootResult = result
	return &e
}

// BootResultOf returns the first boot-count sub-code attached to an *Error in err's unwrap chain whose Code matches
// CodeOf(err), or "" when none is set.
func BootResultOf(err error) string {
	code := CodeOf(err)
	if code == "" {
		return ""
	}
	for ; err != nil; err = errors.Unwrap(err) {
		e, ok := err.(*Error)
		if !ok {
			continue
		}
		if e.Code == code && e.bootResult != "" {
			return e.bootResult
		}
	}
	return ""
}

// DetailsOf follows the same pre-order traversal as errors.As, including
// errors.Join. An outer detail wins, then the first branch that sets it.
func DetailsOf(err error) map[string]string {
	var out map[string]string
	walk(err, func(e *Error) {
		for k, v := range e.Details {
			if _, set := out[k]; set {
				continue
			}
			if out == nil {
				out = make(map[string]string)
			}
			out[k] = v
		}
	})
	return out
}

func walk(err error, visit func(*Error)) {
	for ; err != nil; err = errors.Unwrap(err) {
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			for _, child := range joined.Unwrap() {
				walk(child, visit)
			}
			return
		}
		if e, ok := err.(*Error); ok {
			if e == nil {
				return
			}
			visit(e)
		}
	}
}

// CodeOf returns the code of the first *Error in err's chain, Internal for any other non-nil error, "" for nil.
func CodeOf(err error) string {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return Internal
}

// As returns the first *Error in err's chain, wrapping other errors as Internal.
func As(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Code: Internal, Message: err.Error(), Cause: err}
}

// ExitCode maps an error to the process exit code (part of the contract, see README):
// 0 ok, 1 internal / other, 2 usage / invalid argument / license declined, 3 not found / app not installed, 4 not
// ready / precheck failed / unsupported, 5 busy / already exists / port conflict, 6 timeout, 7 launch failed / app
// launch failed, 8 canceled, 9 update or
// components unavailable / rejected, proxy unavailable, 10 insufficient memory.
func ExitCode(err error) int {
	switch CodeOf(err) {
	case "":
		return 0
	case Usage, InvalidArgument, LicenseDeclined:
		return 2
	case NotFound, AppNotInstalled:
		return 3
	case NotReady, PrecheckFailed, Unsupported:
		return 4
	case Busy, AlreadyExists, PortConflict:
		return 5
	case Timeout:
		return 6
	case LaunchFailed, AppLaunchFailed:
		return 7
	case Canceled:
		return 8
	case UpdateUnavailable, UpdateRejected, ComponentsUnavailable, ComponentsRejected, ProxyUnavailable:
		return 9
	case InsufficientMemory:
		return 10
	default:
		return 1
	}
}

// NotStarted marks only failures known to precede target exec. Lost replies
// and post-exec observation failures must never carry this marker.
type NotStarted struct{ Err error }

func (e *NotStarted) Error() string { return e.Err.Error() }
func (e *NotStarted) Unwrap() error { return e.Err }
func BeforeStart(err error) error {
	if err == nil {
		return nil
	}
	return &NotStarted{err}
}

func DidNotStart(err error) bool {
	var e *NotStarted
	return errors.As(err, &e)
}
