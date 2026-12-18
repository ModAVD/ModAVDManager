//go:build windows

package emu

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/guest"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
)

func TestAfterBootCaptivePortalHTTPSURLBothEngines(t *testing.T) {
	const oldURL = "https://existing.example.com/204"
	const url = "https://probe.example.com/generate_204"
	fakeNextQemu(t)
	noQemuProcesses(t)
	fastDebloatWait(t)
	withVar(t, &afterBootParallel, false)

	for _, kind := range []engine.Kind{engine.Classic, engine.Next} {
		t.Run(string(kind), func(t *testing.T) {
			r, _ := portPlanRoot(t)
			var messages []string
			m := New(r, logx.New(func(_ logx.Level, message string) { messages = append(messages, message) }))
			req := CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")}
			var inst *avd.Instance
			if kind == engine.Next {
				inst = nextBootInstance(t, m, req)
				m.recordNextDebloatVersion(inst.Index)
			} else {
				i := 6
				req.Index, req.filesOnly = &i, true
				if _, err := m.Create(t.Context(), req); err != nil {
					t.Fatal(err)
				}
				var err error
				inst, err = m.instance(i)
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := m.writeInitMeta(inst.Index, true, "pixel", "", false, "", nil); err != nil {
				t.Fatal(err)
			}
			f := &nextBootFake{}
			var calls []string
			guestURL, denied := oldURL, false
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				if slices.Contains(args, "push") && args[len(args)-1] == guest.Remote(guest.NetProbe) {
					calls = append(calls, "push")
					return 0
				}
				if len(args) > 1 && args[len(args)-2] == "shell" {
					cmd := args[len(args)-1]
					switch cmd {
					case readCaptivePortalHTTPS:
						calls = append(calls, "get")
						fmt.Fprintln(out, guestURL)
						return 0
					case "sh " + guest.Remote(guest.NetProbe) + " daemon " + nextPlayFallbackHTTPSURL:
						calls = append(calls, "check")
						return 0
					case captivePortalHTTPSCommand(url):
						calls = append(calls, "put")
						if denied {
							fmt.Fprintln(stderr, url)
							return 1
						}
						guestURL = url
						return 0
					}
				}
				return f.exec(ctx, args, out, stderr)
			}
			settings := instsettings.Defaults()
			// The independent tuning paths need no live scripts or caches in
			// this test. In particular, the Next Play image can set the probe
			// as ordinary ADB shell even when KernelSU is turned off.
			settings.DownloadDisk, settings.ResourceWatch = false, false
			settings.LaunchPrefetch, settings.BakeLibPatches = false, false
			if kind == engine.Next {
				settings.NextKernelSU = "off"
			}
			run := func(wantCalls ...string) {
				t.Helper()
				calls = nil
				ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
				defer cancel()
				got, err := m.afterBoot(ctx, inst, settings, setupAdopted, "", time.Time{}, "", "", &progressor{})
				if err != nil || got.nextRestart || !slices.Equal(calls, wantCalls) {
					t.Fatalf("boot = %+v, err = %v, probe calls = %v, want %v", got, err, calls, wantCalls)
				}
			}
			if inst.NextPlay() {
				// The guest's script decides; the manager neither reads nor writes the setting itself.
				run("push", "check")
				if guestURL != oldURL {
					t.Fatal("the fallback check changed the guest setting from the host")
				}
			} else {
				run()
				if guestURL != oldURL {
					t.Fatal("non-Play instance changed its existing probe")
				}
			}
			settings.CaptivePortalHTTPSURL = url
			run("get", "put", "get")
			if guestURL != url {
				t.Fatal("the override was not applied")
			}
			run("get")
			guestURL, denied = oldURL, true
			run("get", "put")
			logs := strings.Join(messages, "\n")
			if !strings.Contains(logs, "未能保存 HTTPS 联网探测地址") || strings.Contains(logs, url) {
				t.Fatalf("logs do not contain a privacy-safe warning: %s", logs)
			}
		})
	}
}
