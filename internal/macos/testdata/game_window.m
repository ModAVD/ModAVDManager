// A separate AppKit process owns the test window. Announce it only after
// hiding, so the manager observes the same initial state as a reused app.
#import <AppKit/AppKit.h>
#include <stdio.h>

int main(void) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
        NSWindow *window = [[NSWindow alloc] initWithContentRect:NSMakeRect(50, 50, 100, 80)
                                                      styleMask:NSWindowStyleMaskTitled
                                                        backing:NSBackingStoreBuffered defer:NO];
        [[NSNotificationCenter defaultCenter]
            addObserverForName:NSApplicationDidFinishLaunchingNotification
                        object:NSApp
                         queue:nil
                    usingBlock:^(NSNotification *note) {
            [window makeKeyAndOrderFront:nil];
            [NSApp hide:nil];
            __block BOOL ready = NO;
            [NSTimer scheduledTimerWithTimeInterval:0.05 repeats:YES block:^(NSTimer *timer) {
                if (!ready && NSApp.hidden) {
                    ready = YES;
                    puts("hidden");
                    fflush(stdout);
                } else if (ready && !NSApp.hidden && window.visible) {
                    fprintf(stderr, "AppKit window visible, active=%d\n", NSApp.active);
                    exit(0);
                }
            }];
            dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 10 * NSEC_PER_SEC),
                           dispatch_get_main_queue(), ^{
                fprintf(stderr, "AppKit window timed out: hidden=%d visible=%d\n",
                        NSApp.hidden, window.visible);
                exit(1);
            });
        }];
        [NSApp run];
    }
    return 1;
}
