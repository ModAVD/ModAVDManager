//go:build darwin && arm64 && cgo

#import <AppKit/AppKit.h>
#include <libproc.h>
#include <stdint.h>
#include <unistd.h>

int modavd_activate_game_window(uint32_t pid, uint64_t created) {
    @autoreleasepool {
        // Retain the application identity before checking the process start
        // time. A replacement with a reused PID must not get activation.
        NSRunningApplication *app =
            [NSRunningApplication runningApplicationWithProcessIdentifier:(pid_t)pid];
        struct proc_bsdinfo info = {0};
        if (!app || app.terminated ||
            proc_pidinfo((pid_t)pid, PROC_PIDTBSDINFO, 0, &info, sizeof(info)) != sizeof(info) ||
            info.pbi_uid != geteuid() ||
            info.pbi_start_tvsec * 1000000ULL + info.pbi_start_tvusec != created) {
            return 0;
        }
        if (app.hidden) {
            [app unhide];
        }
        return [app activateWithOptions:NSApplicationActivateAllWindows];
    }
}
