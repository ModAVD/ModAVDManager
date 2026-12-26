package appctl

import (
	"strings"
	"testing"

	"modavd/internal/errs"
)

func TestInstallRefused(t *testing.T) {
	for _, tc := range []struct {
		out, part string
		advice    bool
	}{
		{"INSTALL_FAILED_INSUFFICIENT_STORAGE", "存储容量不足", true},
		{"INSTALL_FAILED_UPDATE_INCOMPATIBLE", "来源不同", true},
		{"INSTALL_FAILED_SHARED_USER_INCOMPATIBLE", "来源不同", true},
		{"INSTALL_FAILED_VERSION_DOWNGRADE", "版本更高", true},
		{"INSTALL_FAILED_OLDER_SDK", "不兼容", false},
		{"INSTALL_PARSE_FAILED_BAD_MANIFEST", "安装包无效", true},
		{"INSTALL_FAILED_INVALID_APK", "安装包无效", true},
		{"INSTALL_FAILED_OTHER", "没能识别原因", false},
	} {
		t.Run(tc.out, func(t *testing.T) {
			raw := "Failure [" + tc.out + "]"
			err := InstallRefused(7, "game.apk", raw).WithOutput(raw)
			if err.Code != errs.Internal || !strings.Contains(err.Message, "实例 7") ||
				!strings.Contains(err.Message, tc.part) || strings.Contains(err.Message, tc.out) ||
				!strings.Contains(errs.OutputOf(err), tc.out) || (err.Advice != "") != tc.advice {
				t.Fatalf("ordinary refusal: %#v", err)
			}
		})
	}
}
