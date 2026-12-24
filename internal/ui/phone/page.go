// Package phonepage is the page a phone opens (internal/phone serves it). It is apart from the manager's own page, web/:
// nothing of that can be asked for on the phone port.
package phonepage

import (
	"embed"
	"io/fs"
)

//go:embed web
var embedded embed.FS

// Files is web/.
func Files() (fs.FS, error) { return fs.Sub(embedded, "web") }
