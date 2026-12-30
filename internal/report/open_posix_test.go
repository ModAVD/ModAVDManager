//go:build darwin || linux

package report

import "modavd/internal/posix"

var testOpen = posix.OpenDiagnostic
