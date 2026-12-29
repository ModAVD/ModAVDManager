//go:build (!darwin || !cgo) && (!linux || !amd64)

package adb

import (
	"modavd/internal/host"
	"modavd/internal/root"
)

const serverConflictReason = "它不是 adb"

func prepareServerRoot(*root.Root) error { return nil }

func serverBaseEnv(env []string) []string { return env }

// Preserve the native Windows server check, including an unreadable name.
func serverBelongsTo(_ *root.Root, _ int, _ uint32, name string) bool {
	return name == "" || isAdbName(name)
}

// A foreign server may also answer host:version. Only record a child of
// this root's start-server client, even when another root shares its SDK.
func privateServerChild(client, server host.Process) bool {
	return server.PPID == client.PID && server.Created >= client.Created
}

// Keep Windows' original startup wait: it observes the listening state after
// spawning adb. Darwin additionally verifies who acquired the port.
func (c *Client) startedServerListening(_ serverKind, port int) (bool, error) {
	return c.listening(port)
}

func registrationStillOwned(*Client, int, host.Process) bool { return true }
func qemuListenerUnchanged(host.Process, int) bool           { return true }
