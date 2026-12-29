package ui

import (
	"encoding/json"
	"regexp"
	"testing"

	"modavd/internal/i18n"
)

func TestLocalizeJSON(t *testing.T) {
	in := []byte(`{"summary":"3 秒","message":"3 秒","advice":"3 秒","title":"3 秒","warnings":["3 秒"],"big":12345678901234567890,` +
		`"zip_path":"other.zip","privacy_note":"3 秒","items":[{"title":"3 秒","reason":"3 秒","id":"3 秒"}],` +
		`"details":{"reason":"3 秒"},"job":{"error":{"code":"3 秒","message":"3 秒"}}}` + "\n")
	if got := localizeJSON(in); string(got) != string(in) {
		t.Fatalf("Chinese changed the bytes: %s", got)
	}
	i18n.Set(i18n.English)
	defer i18n.Set(i18n.Chinese)
	var v map[string]any
	out := localizeJSON(in)
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatal(err)
	}
	en := i18n.T("3 秒")
	if en == "3 秒" {
		t.Fatal("no English for the test key")
	}
	item := v["items"].([]any)[0].(map[string]any)
	job := v["job"].(map[string]any)["error"].(map[string]any)
	for name, got := range map[string]any{
		"summary": v["summary"], "message": v["message"], "advice": v["advice"], "warnings": v["warnings"].([]any)[0],
		"item title": item["title"], "item reason": item["reason"], "job error": job["message"],
	} {
		if got != en {
			t.Errorf("%s: %v", name, got)
		}
	}
	for name, got := range map[string]any{
		"title": v["title"], "item id": item["id"], "details": v["details"].(map[string]any)["reason"], "code": job["code"],
	} {
		if got != "3 秒" {
			t.Errorf("%s translated: %v", name, got)
		}
	}
	if string(json.RawMessage(out)) == "" || !json.Valid(out) || out[len(out)-1] != '\n' {
		t.Errorf("output %q", out)
	}
	var big struct{ Big json.Number }
	json.Unmarshal(out, &big)
	if big.Big != "12345678901234567890" {
		t.Errorf("number %s", big.Big)
	}
}

// The reason a probe failed is part of a sentence of the settings page, so none of it may stay Chinese.
func TestHostGPUErrorIsLocalized(t *testing.T) {
	i18n.Set(i18n.English)
	defer i18n.Set(i18n.Chinese)
	for _, reason := range []string{
		"这台电脑无法加载 Vulkan 图形组件", "无法加载 Vulkan：vulkan-1.dll", "Vulkan 显卡枚举没有返回结果",
		"Vulkan 显卡枚举失败（VkResult -3）", "Vulkan 显卡枚举异常",
	} {
		in, err := json.Marshal(HostGPUList{Supported: true, Error: "无法枚举显卡：" + reason})
		if err != nil {
			t.Fatal(err)
		}
		if out := localizeJSON(in); regexp.MustCompile(`\p{Han}`).Match(out) {
			t.Errorf("still Chinese: %s", out)
		}
	}
}
