// Copyright 2026 3265204

//go:build linux && amd64 && gtk3 && cgo

// Package uiwindow owns the Linux desktop child. Only modavd-gui links GTK.
package uiwindow

/*
#cgo pkg-config: gtk+-3.0
#include <gtk/gtk.h>

static void preferDark(gboolean dark) {
    GtkSettings *settings = gtk_settings_get_default();
    if (settings != NULL)
        g_object_set(settings, "gtk-application-prefer-dark-theme", dark, NULL);
}
*/
import "C"

import (
	"bufio"
	"io"
	"net/url"
	"strconv"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// Run receives the login URL through an anonymous pipe. The pipe stays open
// for focus requests and closes when the manager exits, even after a crash.
func Run(input io.Reader) int {
	in := bufio.NewScanner(input)
	if !in.Scan() || !validLogin(in.Text()) {
		return 2
	}
	app := application.New(application.Options{Name: "ModAVD"})
	// WebKitGTK derives prefers-color-scheme from GTK settings. On KDE they
	// can differ from the desktop portal. Keep explicit page choices in CSS.
	app.Event.OnApplicationEvent(events.Linux.ApplicationStartup, func(*application.ApplicationEvent) {
		if app.Env.IsDarkMode() {
			preferDark(true)
		}
	})
	app.Event.OnApplicationEvent(events.Linux.SystemThemeChanged, func(e *application.ApplicationEvent) {
		preferDark(e.Context().IsDarkMode())
	})
	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name: "ModAVDManager", Title: "ModAVD", URL: in.Text(),
		Width: 1180, Height: 760, MinWidth: 900, MinHeight: 560,
	})
	go func() {
		for in.Scan() {
			if in.Text() == "focus" {
				if window.IsMinimised() {
					window.UnMinimise()
				}
				window.Focus()
			}
		}
		app.Quit()
	}()
	if err := app.Run(); err != nil {
		return 1
	}
	return 0
}

func preferDark(dark bool) {
	application.InvokeAsync(func() {
		if dark {
			C.preferDark(C.TRUE)
		} else {
			C.preferDark(C.FALSE)
		}
	})
}

func validLogin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return false
	}
	token := u.Query().Get("t")
	return token != "" && raw == "http://127.0.0.1:"+strconv.Itoa(port)+"/?t="+url.QueryEscape(token)
}
