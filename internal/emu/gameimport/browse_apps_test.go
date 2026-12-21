// SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"encoding/base64"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestExternalBrowseLabels(t *testing.T) {
	var calls []string
	row := func(pkg, s string) string { return pkg + "\t" + base64.StdEncoding.EncodeToString([]byte(s)) + "\n" }
	d := importDevice{exec: func(ctx context.Context, args ...string) (string, error) {
		script := args[len(args)-1]
		calls = append(calls, script)
		if script == "pm list packages -3 --user 0" {
			return "package:a.same\npackage:b.same\npackage:c.none\npackage:d.literal\n", nil
		}
		if script != labelCommand() {
			t.Fatalf("unexpected adb call")
		}
		return row("b.same", "示例游戏") + row("a.same", "示例游戏") + row("d.literal", "Ａ\u202EＰ\n奖") + row("e.not.listed", "unknown") + "c.none\t!bad-base64\n", nil
	}}
	got, err := externalBrowseApps(context.Background(), d)
	want := []ImportApp{{Package: "a.same", Name: "示例游戏"}, {Package: "b.same", Name: "示例游戏"}, {Package: "c.none"}, {Package: "d.literal", Name: "ＡＰ 奖"}}
	if err != nil || !reflect.DeepEqual(got, want) || len(calls) != 2 {
		t.Fatalf("got %+v %v; adb calls %d", got, err, len(calls))
	}
	if n := len(calls[1]); n > 12000 {
		t.Fatalf("unbounded Windows adb command: %d", n)
	}
}

func TestExternalBrowseLabelFailureAndCancellation(t *testing.T) {
	missing := errors.New("optional label service unavailable")
	for _, tc := range []struct {
		name   string
		cancel bool
	}{{"optional failure", false}, {"dialog closed", true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			d := importDevice{exec: func(c context.Context, args ...string) (string, error) {
				if strings.Contains(args[len(args)-1], "pm list packages") {
					return "package:example.game\n", nil
				}
				if _, ok := c.Deadline(); !ok {
					t.Fatal("label probe has no deadline")
				}
				if tc.cancel {
					stop()
				}
				return "", missing
			}}
			apps, err := externalBrowseApps(ctx, d)
			if tc.cancel {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("err=%v", err)
				}
				return
			}
			if err != nil || len(apps) != 1 || apps[0].Package != "example.game" || apps[0].Name != "" {
				t.Fatalf("%+v %v", apps, err)
			}
		})
	}
	d := importDevice{exec: func(context.Context, ...string) (string, error) { return "", missing }}
	if _, err := externalBrowseApps(context.Background(), d); !errors.Is(err, missing) {
		t.Fatalf("listing errors must not be masked: %v", err)
	}
}
