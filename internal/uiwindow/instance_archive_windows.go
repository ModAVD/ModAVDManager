// SPDX-License-Identifier: AGPL-3.0-or-later

package uiwindow

import (
	"encoding/json"
	"fmt"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func pickInstanceArchive(app *application.App, window *application.WebviewWindow, origin string, save bool) {
	filters := []application.FileFilter{{DisplayName: "ModAVD (*.modavd)", Pattern: "*.modavd"}}
	var path string
	var err error
	if save {
		path, err = app.Dialog.SaveFileWithOptions(&application.SaveFileDialogOptions{
			Window: window, Filters: filters, Filename: "ModAVD.modavd", CanCreateDirectories: true,
		}).PromptForSingleSelection()
	} else {
		path, err = app.Dialog.OpenFileWithOptions(&application.OpenFileDialogOptions{
			Window: window, Filters: filters, CanChooseFiles: true,
		}).PromptForSingleSelection()
	}
	// Wails v3.1.0 passes the Windows dialog's private cancellation sentinel through as this error text.
	body, _ := json.Marshal(struct {
		Path   string `json:"path"`
		Failed bool   `json:"failed"`
	}{path, err != nil && err.Error() != "cancelled by user"})
	// A page navigation while the picker was open must not disclose the local path to a new origin.
	window.ExecJS(fmt.Sprintf("if (location.origin === %q) window.dispatchEvent(new CustomEvent('modavd-instance-archive-path',{detail:%s}))", origin, body))
}
