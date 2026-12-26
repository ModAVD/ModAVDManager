package gameimport

import (
	"strings"
	"testing"
)

func TestInstallRefused(t *testing.T) {
	for out, want := range map[string]string{
		"Failure [INSTALL_FAILED_INSUFFICIENT_STORAGE: x]":                      "存储容量不足",
		"Failure [INSTALL_FAILED_UPDATE_INCOMPATIBLE: signatures do not match]": "来源不同",
		"Failure [INSTALL_FAILED_VERSION_DOWNGRADE]":                            "版本更高",
		"Failure [INSTALL_FAILED_NO_MATCHING_ABIS: x]":                          "不支持目标实例的安卓版本",
		"Failure [INSTALL_FAILED_OTHER]":                                        "没能识别原因",
	} {
		if got := installRefused("com.x", out).Message; !strings.Contains(got, want) || strings.Contains(got, "INSTALL_") {
			t.Errorf("%s: %q", out, got)
		}
	}
}
