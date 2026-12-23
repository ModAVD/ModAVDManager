package report

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/logx"
	"modavd/internal/root"
)

// The names and addresses of phones are in the manager's log and in no package made from it, whole or for one instance,
// also when only the end of the log is taken and begins inside one.
func TestCollectLeavesPhonesOut(t *testing.T) {
	line := "2026-01-14 12:00:00.000 [信息] 手机访问：配对成功" + logx.Private("Somebody's phone，192.168.77.50") + "\n"
	for _, instances := range [][]int{nil, {1}} {
		for _, tail := range []int64{managerLogTailBytes, int64(len(line)) + 20} {
			useGoldenZone(t, "full")
			f := newFixture(t, "full", testTempDir(t), "")
			guardDials(t, f.adbPort)
			for _, name := range []string{"modavd-ui.log", "modavd-ui.log.1"} {
				if err := os.WriteFile(filepath.Join(f.root, root.LogsDir, name), []byte(strings.Repeat(line, 4)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			old := managerLogTailBytes
			managerLogTailBytes = tail
			res, err := collect(context.Background(), f.root, f.host, CollectOptions{
				Instances: instances, OutDir: filepath.Join(f.base, "out"), StageDir: filepath.Join(f.base, "stage"), NoExplorer: true,
				now: func() time.Time { return f.now }, getenv: f.getenv, pid: 4321,
			})
			managerLogTailBytes = old
			if err != nil {
				t.Fatal(err)
			}
			_, files := readZip(t, res.ZipPath)
			for _, name := range []string{"logs/modavd-ui.log", "logs/modavd-ui.log.1"} {
				if !strings.Contains(string(files[name]), "配对成功〔仅本机〕") {
					t.Errorf("%v, last %d bytes: %s is %q", instances, tail, name, files[name])
				}
			}
			for name, data := range files {
				if strings.Contains(string(data), "Somebody") || strings.Contains(string(data), "192.168.77") || strings.Contains(string(data), "77.50") {
					t.Errorf("%v, last %d bytes: the phone is in %s", instances, tail, name)
				}
			}
		}
	}
}
