//go:build !linux || !amd64

package ui

import (
	"context"
	"net/http"

	"modavd/internal/update"
)

const linuxDesktop = false

func (s *server) linuxDesktopStatus(*update.Updater, *update.Status) {}
func (s *server) checkForUpdates(ctx context.Context) (*update.Status, error) {
	return s.updater().Check(ctx)
}
func (s *server) applyLinuxDesktop(http.ResponseWriter, *[]int, string) bool { return false }
