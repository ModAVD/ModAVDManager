package report

import "testing"

// Whole log lines and what is left of them. Each is one that a filter for a single identifier misses, or one that must
// stay readable.
func TestNativeSanitizer(t *testing.T) {
	sanitize := nativeSanitizer("/home/alice/ModAVD", nativeIdentity{
		homes: []string{"/home/alice/"}, hosts: []string{"alice-pc.corp.example.com", "pc"}, users: []string{"alice", "zq", "ubuntu"},
		release: "5.15.153.1-microsoft-standard-WSL2\n",
	})
	const dropped = "[含账号或凭据字段的整行已移除]"
	for _, tc := range []struct{ in, want string }{
		// the home folder and other paths after any character
		{"open [/home/alice/Documents/a.txt] failed", "open [[路径]] failed"},
		{"a|/home/alice/x b>/home/alice/y c;/home/alice/z", "a|[路径] b>[路径] c;[路径]"},
		{"(/home/bob/x) HOME=/home/bob, then ,/home/bob/y", "([路径]) HOME=[路径], then ,[路径]"},
		{"无法打开/home/bob/x", "无法打开[路径]"},
		{"无法打开：/media/bob/usb/x", "无法打开：[路径]"},
		{"ld -L/home/bob/lib -I/Users/carol/include", "ld -L[路径] -I[路径]"},
		{"cd ../../home/bob && cat ~/notes", "cd ..[路径] && cat ~[路径]"},
		{`"/home/alice/My Files/a" and '/srv/b c/d'`, `[路径] and [路径]`},
		{`open /home/bob/My\ Files/a: no such file`, "open [路径]: no such file"},
		{`{"dir":"\/home\/bob\/x"}`, `{"dir":"\[路径]"}`},
		{"/home/ALICE/x /HOME/alice/y", "[路径] [路径]"},
		{"\x1b[31m/home/bob/x\x1b[0m\r", "[路径]"},
		{"Z:\\home\\bob\\x (D:/wine/bob)", "[路径] ([路径])"},
		// the installation's own folder keeps what is below it
		{"[/home/alice/ModAVD/avd/mas_1.avd/config.ini]", "[[本机标识]/avd/mas_1.avd/config.ini]"},
		{"/home/alice/ModAVD2/x,/home/alice/ModAVD-old/x /home/alice/ModAVD-old", "[路径] [路径]"},
		{"read avd/mas_1.avd/config.ini, 12 KB/s, 前台/后台", "read avd/mas_1.avd/config.ini, 12 KB/s, 前台/后台"},
		// names
		{"started by Alice on ALICE-PC.CORP.EXAMPLE.COM", "started by [本机标识] on [本机标识]"},
		{"alice-pc.lan and db1.corp.example.com answered PC", "[本机标识] and db1.[本机标识] answered [本机标识]"},
		{"al\x07ice as ZQ in Ubuntu 26.04, pci zqx", "[本机标识] as [本机标识] in Ubuntu 26.04, pci zqx"},
		{"uid_line kvm:x:36:bob,carol", "uid_line [用户组]"},
		{"The KVM line in /etc/group is: [kvm:x:36:bob,carol]", "The KVM line in [路径] is: [[用户组]]"},
		// logins and addresses with them
		{"proxy alice:hunter2@10.0.0.1:8080", "proxy [登录信息]"},
		{"proxy=bob:p@ss/w:rd@proxy.example.com:8080, next", "proxy=[登录信息], next"},
		{"bob@example.com:pw@host", "[登录信息]"},
		{"代理：bob:pw@proxy", "代理：[登录信息]"},
		{"use socks5://bob:pw@10.0.0.1:1080 or HTTP://10.0.0.2/x", "use [URL] or [URL]"},
		{"mail alice@example.com", "mail [邮箱]"},
		{"token=abc", dropped},
		{"to\x00ken=abc", dropped},
		// network addresses
		{"mac 02:42:ac:11:00:02 02-42-AC-11-00-02 lan_02-42-ac-11-00-02", "mac [MAC] [MAC] lan_[MAC]"},
		{"to fe80::1ff:fe23:4567:890a%eth0, [2001:db8::1]:5555, ::ffff:192.168.1.5", "to [IP], [[IP]]:5555, [IP]"},
		{"地址fe80::1 eth0:fe80::2 2001:db8:1:2:3:4:5:6 fe80::/64", "地址[IP] eth0:[IP] [IP] [IP][路径]"},
		{"192.168.1.23:7890 eth_10.0.0.5 地址10.0.0.6.", "[IP] eth_[IP] 地址[IP]."},
		// what must stay
		{"12:34:56 12:34:56.789 [01:02:03]", "12:34:56 12:34:56.789 [01:02:03]"},
		{"2026-12-28T12:34:56.123456789+01:00 elapsed_ms=2419", "2026-12-28T12:34:56.123456789+01:00 elapsed_ms=2419"},
		{"2026-12-28T12:34:56Z phase=adb-transport", "2026-12-28T12:34:56Z phase=adb-transport"},
		{"emulator version 36.3.10.0 (build_id 14472402)", "emulator version 36.3.10.0 (build_id 14472402)"},
		{"Pkg.Revision=37.1.11.0 Vulkan 1.3.290.0 v2.0.1.4", "Pkg.Revision=37.1.11.0 Vulkan 1.3.290.0 v2.0.1.4"},
		{"kernel 5.15.153.1-microsoft-standard-WSL2 6.8.0-45-generic", "kernel 5.15.153.1-microsoft-standard-WSL2 6.8.0-45-generic"},
		{"gfxstream::vk::VkDecoder std::dec::x at 0000:03:00.0 1002:744c", "gfxstream::vk::VkDecoder std::dec::x at 0000:03:00.0 1002:744c"},
		{"2026-12-28-12-34-56-78", "2026-12-28-12-34-56-78"},
	} {
		if got := sanitize(tc.in); got != tc.want {
			t.Errorf("%q\n got %q\nwant %q", tc.in, got, tc.want)
		}
	}
	if in := "Alice on localhost"; nativeSanitizer("", nativeIdentity{hosts: []string{"localhost", ""}, users: []string{"", "x"}})(in) != in {
		t.Error("a name of every computer was removed")
	}
}
