package engine

// ProcessModel selects the child environment, registration directory,
// ownership proof and shutdown protocol independently of window support.
type ProcessModel uint8

const (
	SDKProcess ProcessModel = iota + 1
	WindowsNextProcess
	LinuxNextProcess
	DarwinNextProcess
)
