package report

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/hostsample"
	"modavd/internal/root"
)

func TestHostSamplesOnlyPacksNamedWindowsAndFields(t *testing.T) {
	dir := t.TempDir()
	c := collector{ctx: context.Background(), stage: t.TempDir()}
	for k, v := range map[string]string{
		hostsample.Current:            `{"reason":"checkpoint","command_line":"private argument","samples":[{"metrics":{"top_cpu":[{"name":"game.exe","path":"private directory"}]}}]}`,
		hostsample.Interrupted:        `{"reason":"checkpoint","samples":[{"metrics":{"top_cpu":[{"name":"private/path.exe"}]}}]}`,
		"host-samples-arbitrary.json": "private text",
	} {
		if err := os.WriteFile(filepath.Join(dir, k), []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := listFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	c.hostSamples(dir, files)
	result := filepath.Join(c.stage, root.LogsDir)
	got, err := os.ReadDir(result)
	if err != nil || len(got) != 1 || got[0].Name() != hostsample.Current {
		t.Fatalf("staged: %v %v", got, err)
	}
	b, err := os.ReadFile(filepath.Join(result, hostsample.Current))
	if err != nil || strings.Contains(string(b), "private ") || !strings.Contains(string(b), "game.exe") {
		t.Fatalf("projection %s, %v", b, err)
	}
}
