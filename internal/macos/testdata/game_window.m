// Exercise the same native entry point as cgo on a worker thread. The
// probe only addresses its own process. AppKit runs on the main thread.
#import <AppKit/AppKit.h>
#include <libproc.h>
#include <unistd.h>

int modavd_activate_game_window(uint32_t pid, uint64_t created);

int main(void) {
    @autoreleasepool {
        struct proc_bsdinfo info = {0};
        const pid_t pid = getpid();
        if (proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &info, sizeof(info)) != sizeof(info)) {
            return 1;
        }
        const uint64_t created = info.pbi_start_tvsec * 1000000ULL + info.pbi_start_tvusec;
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
        NSWindow *window = [[NSWindow alloc] initWithContentRect:NSMakeRect(50, 50, 100, 80)
                                                    styleMask:NSWindowStyleMaskTitled
                                                      backing:NSBackingStoreBuffered defer:NO];
        [NSNotificationCenter.defaultCenter
            addObserverForName:NSApplicationDidHideNotification
                        object:NSApp
                         queue:NSOperationQueue.mainQueue
                    usingBlock:^(NSNotification *notification) {
            [NSThread detachNewThreadWithBlock:^{
                if (NSThread.isMainThread || modavd_activate_game_window(pid, created + 1)) {
                    exit(3);
                }
                if (!modavd_activate_game_window(pid, created)) {
                    exit(4);
                }
                dispatch_async(dispatch_get_main_queue(), ^{
                    // Activation returns before the WindowServer necessarily
                    // delivers the visibility change.
                    [NSTimer scheduledTimerWithTimeInterval:0.05 repeats:YES block:^(NSTimer *timer) {
                        if (!NSApp.hidden && window.visible) {
                            exit(0);
                        }
                    }];
                });
            }];
        }];
        dispatch_async(dispatch_get_main_queue(), ^{
            [window makeKeyAndOrderFront:nil];
            [NSApp hide:nil];
        });
        [NSApp run];
    }
    return 5;
}
