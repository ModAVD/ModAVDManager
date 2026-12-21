//go:build windows

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"modavd/internal/report"
)

// scriptPrivacyHead is the first line of collect-info.ps1's privacy note; report.PrivacyNote says it differently.
const scriptPrivacyHead = "隐私提示：问题包只保存在本机，脚本不会上传。"

// golden reads what a package script printed for a test scenario (internal/report/testdata/golden), LF line ends.
func golden(t *testing.T, parts ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{"..", "report", "testdata", "golden"}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// report-config prints what report-config.ps1 prints: a blank line, the lines, a blank line, the clipboard line.
func TestHumanReportConfigMatchesScript(t *testing.T) {
	for _, name := range []string{"full", "bare"} {
		want := golden(t, name, "report-config.txt")
		ls := strings.Split(strings.TrimSuffix(want, "\n"), "\n")
		res := &report.ConfigResult{Lines: ls[1 : len(ls)-2], Message: ls[len(ls)-1]}
		var b bytes.Buffer
		humanReportConfig(&b, res)
		if b.String() != want {
			t.Errorf("%s:\n got  %q\n want %q", name, b.String(), want)
		}
	}
}

// collect-info ends like collect-info.ps1: the zip, its size, the privacy note, then what to add or what failed.
func TestHumanCollectInfoMatchesScript(t *testing.T) {
	for _, c := range []struct {
		name     string
		mas      bool
		problems []string
	}{{"full", true, nil}, {"bare", false, []string{"杀毒软件：无效命名空间 "}}} {
		console := golden(t, c.name, "collect-console.txt")
		want := console[strings.Index(console, "\n收集完成。\n"):]
		// but for the first line of the privacy note (report.PrivacyNote): a script no longer collects
		head, _, _ := strings.Cut(report.PrivacyNote, "\r\n")
		if strings.Count(want, scriptPrivacyHead+"\n") != 1 {
			t.Fatalf("%s: the script's privacy note head not found once", c.name)
		}
		want = strings.Replace(want, scriptPrivacyHead+"\n", head+"\n", 1)
		// and for what it says differently on purpose (report's reworded)
		want = strings.Replace(want, "魔改AVD问题信息-", "ModAVD-问题信息-", 1)
		want = strings.Replace(want, "实例配置、AUTO-MAS 日志（mas 文件夹）；", "实例配置；找到 AUTO-MAS 时还有它的日志（mas 文件夹）；", 1)
		want = strings.Replace(want, "；模拟器近 7 天崩溃过的话还有崩溃转储（crash 文件夹）。", "、安卓的崩溃记录，加了 --bugreport 时还有完整的系统报告；模拟器近 7 天崩溃过的话还有崩溃转储。安卓的崩溃记录和系统报告只放在 crash 文件夹。", 1)
		want = strings.Replace(want, "贴 summary.txt 和日志，或者上传删掉 crash 文件夹后的问题包。上传前看一眼，不想公开的内容先删掉。", "贴检查过的 summary.txt 和文本日志。公开问题包前，请删掉 crash 文件夹和 logs/mas_*-crashdumps/ 下的诊断转储，再检查并删掉其他不想公开的内容。", 1)
		want = strings.Replace(want, "不要公开：crash 文件夹（崩溃转储，含模拟器进程的线程栈和少量内存片段）。", "不要公开：crash 文件夹（模拟器崩溃转储，含模拟器进程的线程栈和少量内存片段；还有安卓的崩溃记录和加了 --bugreport 时的系统报告）。", 1)
		want = strings.Replace(want, "没找到 AUTO-MAS 安装目录，反馈时请附上 AUTO-MAS 的 debug 文件夹里的日志\n", report.MasMissingNote+"\n", 1)
		res := &report.CollectResult{
			ZipPath: `{{BASE}}\out\ModAVD-问题信息-20260115-120000.zip`, ZipSize: "{{SIZE}}",
			PrivacyNote: report.PrivacyNote, MasFound: c.mas, Problems: c.problems,
		}
		var b bytes.Buffer
		humanCollectInfo(&b, res)
		if got := strings.ReplaceAll(b.String(), "\r\n", "\n"); got != want {
			t.Errorf("%s:\n got  %q\n want %q", c.name, got, want)
		}
	}
}

// collect-info --bugreport reaches CollectOptions; without it the bug report is not taken.
func TestCollectInfoBugReportFlag(t *testing.T) {
	for _, tc := range []struct {
		flags []string
		want  bool
	}{
		{nil, false},
		{[]string{"--bugreport"}, true},
		{[]string{"--bugreport=false"}, false},
	} {
		inv, err := parseArgs(append([]string{"collect-info"}, tc.flags...))
		if err != nil {
			t.Fatal(err)
		}
		if got := inv.boolOpt("bugreport"); got != tc.want {
			t.Errorf("%v: bugreport = %v, want %v", tc.flags, got, tc.want)
		}
	}
}

func TestCollectInstanceFlags(t *testing.T) {
	for _, tc := range []struct {
		flags   []string
		want    []int
		wantErr bool
	}{
		{nil, nil, false},
		{[]string{"--instance", "0", "--instance=mas_2", "--instance", "2"}, []int{0, 2}, false},
		{[]string{"--instance=5"}, nil, true}, {[]string{"--instance=abc"}, nil, true},
	} {
		inv, err := parseArgs(append([]string{"collect-info"}, tc.flags...))
		if err != nil {
			t.Fatal(err)
		}
		got, err := collectInstances(inv.strsOpt("instance"))
		if (err != nil) != tc.wantErr || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%v: got %#v, %v; want %#v, wantErr %t", tc.flags, got, err, tc.want, tc.wantErr)
		}
	}
}
