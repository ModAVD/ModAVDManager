package report

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"modavd/internal/hostdns"
)

type fakeDNS []hostdns.Result

func (f fakeDNS) DNS(context.Context) ([]hostdns.Result, error) { return f, nil }

func TestDNSSection(t *testing.T) {
	result := func(addr, adapter string, ok bool) hostdns.Result {
		return hostdns.Result{Server: hostdns.Server{Addr: netip.MustParseAddr(addr), Adapter: adapter}, OK: ok}
	}
	c := &collector{ctx: t.Context()}
	if err := c.dns(fakeDNS{result("10.9.9.9", "TAP Adapter", false), result("fe80::1%7", "Ethernet", false), result("192.168.1.1", "Ethernet", true)}); err != nil {
		t.Fatal(err)
	}
	want := "1. 10.9.9.9：没有回应  网卡：TAP Adapter\n" +
		"2. fe80::1%7：模拟器用不了（要带网卡编号的 IPv6 地址）  网卡：Ethernet\n" +
		"3. 192.168.1.1：正常  网卡：Ethernet"
	if got := strings.Join(c.lines, "\n"); !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s\nwant the end to be\n%s", got, want)
	}
}
