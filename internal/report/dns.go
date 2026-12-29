package report

import (
	"context"
	"fmt"

	"modavd/internal/hostdns"
)

// dnsHost is a host that can check the computer's DNS servers. It is apart from Host, whose contract stays as it is.
type dnsHost interface {
	DNS(ctx context.Context) ([]hostdns.Result, error)
}

// dns lists the computer's DNS servers in the order Windows prefers them and says which answered (ModAVD/ModAVD#1021).
func (c *collector) dns(h dnsHost) error {
	c.section("电脑的 DNS（生成问题包时检查的；开机时用了哪个见管理器日志）")
	results, err := h.DNS(c.ctx)
	if err != nil {
		return err
	}
	if len(results) == 0 {
		c.L("没有")
	}
	for k, r := range results {
		state := "没有回应"
		switch {
		case !r.Usable():
			state = "模拟器用不了（要带网卡编号的 IPv6 地址）"
		case r.OK:
			state = "正常"
		}
		c.L(fmt.Sprintf("%d. %s：%s  网卡：%s", k+1, r.Addr, state, r.Adapter))
	}
	return nil
}
