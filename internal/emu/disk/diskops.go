package disk

import (
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
)

// ToolRefusal builds the unsupported error for a disk operation not supported by engine k.
func ToolRefusal(i int, k engine.Kind, what string) error {
	if k != engine.Classic && k != engine.Next {
		return errs.Newf(errs.Unsupported, "实例 %d 的引擎 %q 这一版不认识，不能%s", i, k, what)
	}
	return errs.Newf(errs.Unsupported, "新引擎第一版不支持%s", what)
}

// SkipStep checks whether a background boot disk step should be skipped for in's engine.
func (s *Service) SkipStep(in *avd.Instance, op func(engine.DiskOps) bool, what string) bool {
	spec, err := s.StrictEngine(in)
	if err != nil {
		s.log().Infof("%s：已跳过（%v）", what, err)
		return true
	}
	if op(spec.Disk) {
		return false
	}
	s.log().Infof("%s：已跳过", ToolRefusal(in.Index, spec.Kind, what).Error())
	return true
}
