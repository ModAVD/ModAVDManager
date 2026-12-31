//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <Security/Security.h>
#include <bsm/libbsm.h>
#include "display_darwin.h"
#include "proc_darwin.h"
#include <mach/mach.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <unistd.h>

int mv_temporary_root(char *out) {
    char buf[PATH_MAX];
    size_t n = confstr(_CS_DARWIN_USER_TEMP_DIR, buf, sizeof(buf));
    return n && n <= sizeof(buf) && realpath(buf, out) != NULL;
}

static NSString *const displayID = @MV_DISPLAY_IDENTIFIER;

static NSString *teamID(SecCodeRef code) {
    SecStaticCodeRef binary = NULL;
    CFDictionaryRef info = NULL;
    if (SecCodeCopyStaticCode(code, 0, &binary)) return nil;
    OSStatus status = SecCodeCopySigningInformation(binary, kSecCSSigningInformation, &info);
    CFRelease(binary);
    if (status) return nil;
    NSString *team = [(NSDictionary *)info objectForKey:(NSString *)kSecCodeInfoTeamIdentifier];
    team = [[team copy] autorelease];
    CFRelease(info);
    if (![team isKindOfClass:NSString.class] || team.length != 10 ||
        [team rangeOfCharacterFromSet:[[NSCharacterSet characterSetWithCharactersInString:
         @"ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"] invertedSet]].location != NSNotFound) return nil;
    return team;
}

// Pin both roles. Never derive a requirement from the remote process.
static SecRequirementRef requirement(SecCodeRef self, const char *pin, NSString *identifier) {
    NSString *expression;
    if (pin[0]) {
        expression = [NSString stringWithFormat:@"cdhash H\"%s\"", pin];
    } else {
        NSString *team = teamID(self);
        if (!team) return NULL;
        NSString *roles = identifier ? [NSString stringWithFormat:@"identifier \"%@\"", identifier] :
            @"(identifier \"" MV_CLI_IDENTIFIER "\" or identifier \"" MV_MANAGER_CLI_IDENTIFIER
             "\" or identifier \"" MV_MANAGER_IDENTIFIER "\")";
        expression = [NSString stringWithFormat:
            @"anchor apple generic and certificate 1[field.1.2.840.113635.100.6.2.6] exists "
             "and certificate leaf[field.1.2.840.113635.100.6.1.13] exists "
             "and certificate leaf[subject.OU] = \"%@\" and %@", team, roles];
    }
    SecRequirementRef result = NULL;
    if (SecRequirementCreateWithString((CFStringRef)expression, 0, &result)) return NULL;
    return result;
}

static int product_valid(const char *bundle, const char *manager, const char *peer, NSString *role, BOOL directory) {
    @autoreleasepool {
        SecCodeRef self = NULL;
        if (SecCodeCopySelf(0, &self)) return 0;
        SecRequirementRef own = requirement(self, manager, nil);
        SecRequirementRef target = requirement(self, peer, role);
        SecStaticCodeRef code = NULL;
        NSURL *url = [NSURL fileURLWithPath:[NSString stringWithUTF8String:bundle] isDirectory:directory];
        BOOL ok = own && target && !SecCodeCheckValidity(self, 0, own) &&
            !SecStaticCodeCreateWithPath((CFURLRef)url, 0, &code) &&
            !SecStaticCodeCheckValidity(code, kSecCSStrictValidate, target);
        if (code) CFRelease(code);
        if (target) CFRelease(target);
        if (own) CFRelease(own);
        CFRelease(self);
        return ok;
    }
}

int mv_display_valid(const char *bundle, const char *manager, const char *display) {
    return product_valid(bundle, manager, display, displayID, YES);
}

int mv_extras_valid(const char *file, const char *manager, const char *library) {
    if (!!manager[0] != !!library[0]) return 0;
    return product_valid(file, manager, library, @"org.modavd.extras", NO);
}

int mv_display_peer(int fd, int pid, uint64_t created, uid_t uid, const char *pin,
                    unsigned char *previous, int again) {
    @autoreleasepool {
        audit_token_t token = {}, local = {};
        _Static_assert(sizeof(token) == 32, "unexpected Darwin audit token size");
        socklen_t len = sizeof(token);
        mach_msg_type_number_t count = TASK_AUDIT_TOKEN_COUNT;
        if (getsockopt(fd, SOL_LOCAL, LOCAL_PEERTOKEN, &token, &len) || len != sizeof(token) ||
            task_info(mach_task_self(), TASK_AUDIT_TOKEN, (task_info_t)&local, &count) ||
            count != TASK_AUDIT_TOKEN_COUNT || uid != geteuid() ||
            audit_token_to_euid(token) != uid ||
            audit_token_to_asid(token) != audit_token_to_asid(local) ||
            audit_token_to_auid(token) == (au_id_t)-1 || audit_token_to_asid(token) <= 0 ||
            audit_token_to_auid(token) != audit_token_to_auid(local) ||
            audit_token_to_pid(token) != pid || audit_token_to_pidversion(token) <= 0 ||
            !created || owned_birth(pid) != created ||
            (again && memcmp(previous, &token, sizeof(token)))) return 0;
        NSData *data = [NSData dataWithBytes:&token length:sizeof(token)];
        NSDictionary *attrs = @{(NSString *)kSecGuestAttributeAudit: data};
        SecCodeRef self = NULL, peer = NULL;
        if (SecCodeCopySelf(0, &self)) return 0;
        SecRequirementRef target = requirement(self, pin, displayID);
        BOOL ok = target && !SecCodeCopyGuestWithAttributes(NULL, (CFDictionaryRef)attrs, 0, &peer)
            && !SecCodeCheckValidity(peer, 0, target) && owned_birth(pid) == created;
        if (peer) CFRelease(peer);
        if (target) CFRelease(target);
        CFRelease(self);
        if (ok) memcpy(previous, &token, sizeof(token));
        return ok;
    }
}

int mv_display_launch(const char *bundle, const char *key, const char *manifest,
                      int timeoutMs, int showFPS, uint64_t *created, void **handle) {
    @autoreleasepool {
        NSURL *url = [NSURL fileURLWithPath:[NSString stringWithUTF8String:bundle] isDirectory:YES];
        NSWorkspaceOpenConfiguration *config = NSWorkspaceOpenConfiguration.configuration;
        config.createsNewApplicationInstance = YES;
        config.activates = NO;
        config.promptsUserIfNeeded = NO;
        config.environment = @{@"MODAVD_SHOW_FPS": showFPS ? @"1" : @"0"};
        NSMutableArray *args = [NSMutableArray arrayWithObjects:@"--listen", @"--rendezvous",
                                [NSString stringWithUTF8String:key], nil];
        if (manifest[0]) {
            [args addObject:@"--peer-manifest"];
            [args addObject:[NSString stringWithUTF8String:manifest]];
        }
        config.arguments = args;
        NSCondition *condition = [[[NSCondition alloc] init] autorelease];
        __block int pid = 0;
        __block uint64_t start = 0;
        __block NSRunningApplication *launched = nil;
        __block BOOL complete = NO;
        __block BOOL abandoned = NO;
        [NSWorkspace.sharedWorkspace openApplicationAtURL:url configuration:config
            completionHandler:^(NSRunningApplication *app, NSError *error) {
                [condition lock];
                if (!abandoned && !error && app && !app.terminated &&
                    [app.bundleURL.URLByResolvingSymlinksInPath.path
                     isEqualToString:url.URLByResolvingSymlinksInPath.path]) {
                    pid_t candidate = app.processIdentifier;
                    uint64_t birth = owned_birth(candidate);
                    // Launch Services supplies the actual instance. Bind to its
                    // kernel identity, never to a sample of the wall clock.
                    if (birth && !app.terminated && owned_birth(candidate) == birth) {
                        launched = [app retain];
                        pid = candidate;
                        start = birth;
                    }
                }
                complete = YES;
                [condition signal];
                [condition unlock];
            }];
        NSDate *until = [NSDate dateWithTimeIntervalSinceNow:timeoutMs / 1000.0];
        [condition lock];
        while (!complete && [condition waitUntilDate:until]) {}
        abandoned = !complete;
        int result = complete ? pid : -1; // distinguish timeout from a rejected launch
        *handle = launched;
        *created = start;
        [condition unlock];
        return result;
    }
}

// Only the exact object returned by our own launch can be abandoned.
// Never look up a process by PID in order to terminate it.
void mv_display_finish(void *handle, uint64_t created, int abandon) {
    @autoreleasepool {
        NSRunningApplication *app = (NSRunningApplication *)handle;
        if (abandon && !app.terminated && created && owned_birth(app.processIdentifier) == created)
            [app terminate];
        [app release];
    }
}
