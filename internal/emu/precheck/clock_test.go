//go:build !darwin

package precheck

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// useplatformclock slows instances down (ModAVD/ModAVD#888): the check says so and how to turn it off, but it keeps no
// instance from starting. A computer without it has no such item.
func TestCheckClockItem(t *testing.T) {
	old := hostBootOptions
	t.Cleanup(func() { hostBootOptions = old })
	c := &Checker{Root: &root.Root{Dir: testutil.TempDir(t)}}
	clock := func() (item *CheckItem, ready bool) {
		res, err := c.Check(context.Background(), CheckOptions{})
		if err != nil {
			t.Fatal(err)
		}
		k := slices.IndexFunc(res.Items, func(it CheckItem) bool { return it.ID == "clock" })
		if k < 0 {
			return nil, res.Ready
		}
		return &res.Items[k], res.Ready
	}
	hostBootOptions = func() (host.BootOptions, error) {
		return host.ParseBootOptions("HYPERVISORLAUNCHTYPE=AUTO"), nil
	}
	it, without := clock()
	if it != nil {
		t.Errorf("an item without the option: %+v", *it)
	}
	hostBootOptions = func() (host.BootOptions, error) {
		return host.ParseBootOptions("HYPERVISORLAUNCHTYPE=AUTO  USEPLATFORMCLOCK"), nil
	}
	it, with := clock()
	if it == nil || it.OK == nil || *it.OK || it.Blocking || !strings.Contains(it.Advice, "bcdedit /deletevalue useplatformclock") {
		t.Fatalf("item %+v", it)
	}
	if with != without {
		t.Errorf("ready %v with the option, %v without", with, without)
	}
	if _, failed := FirstBlockingFailure([]CheckItem{*it}); failed {
		t.Error("the clock keeps an instance from starting")
	}
	hostBootOptions = func() (host.BootOptions, error) { return nil, os.ErrPermission }
	if it, _ := clock(); it != nil {
		t.Errorf("an item from unreadable options: %+v", *it)
	}
}
