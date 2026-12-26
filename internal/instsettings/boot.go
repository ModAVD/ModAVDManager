package instsettings

import (
	"os"
	"strings"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/logx"
)

// BootSettings is the instance's modavd.toml for this start (instsettings, ModAVD/ModAVD#491), read once per start:
// an instance without one gets the template first (one that is there is never replaced). Nothing here stops a start:
// what of the file is not used is a warning each, and the switches pinned (not auto) are one line in the log (and so
// in the problem report).
func BootSettings(i int, dir string, k engine.Kind, log *logx.Logger) Settings {
	if created, err := EnsureTemplate(dir, k); err != nil {
		log.Warnf("实例 %d 未能写入设置模板，本次按自动设置和已有环境变量开机", i)
		log.Infof("%s: %s", Path(dir), errs.LogText(err))
	} else if created {
		log.Infof("实例 %d 补上了设置文件模板 %s（里面的开关都是 auto）", i, Path(dir))
	}
	// an older file gets the switches of this version's template it does not mention yet, as comments: it is
	// never one warning that stops the start (ModAVD/ModAVD#572)
	if added, err := Complete(dir, k); err != nil {
		log.Warnf("未能为实例 %d 的设置补充说明，本次照常开机", i)
		log.Infof("%s: %s", Path(dir), errs.LogText(err))
	} else if len(added) > 0 {
		log.Infof("实例 %d 的设置文件 %s 补上了 %d 个新开关的说明（都是 auto）: %s", i, Path(dir), len(added), strings.Join(added, "、"))
	}
	s, warnings := Load(dir, os.Getenv)
	s.engine = k
	for _, w := range warnings {
		log.Warnf("实例 %d 的设置: %s", i, w)
	}
	if pinned := s.Fixed(); len(pinned) > 0 {
		log.Infof("实例 %d 这次开机固定了的设置（其余都是 auto）: %s", i, strings.Join(pinned, "；"))
	}
	return s
}
