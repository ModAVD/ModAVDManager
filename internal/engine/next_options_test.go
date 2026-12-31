package engine

import (
	"slices"
	"testing"
)

func TestNextOptionsPerPlatform(t *testing.T) {
	for _, tc := range []struct {
		p                ProcessModel
		render, graphics []string
	}{
		{WindowsNextProcess, []string{"hardware", "software"}, nil},
		{LinuxNextProcess, []string{"hardware", "software"}, []string{"vulkan", "opengl"}},
		{DarwinNextProcess, []string{"hardware"}, nil},
		{SDKProcess, nil, nil},
	} {
		if !slices.Equal(RenderModes(tc.p), tc.render) || !slices.Equal(GraphicsBackends(tc.p), tc.graphics) {
			t.Errorf("process %d: %v, %v", tc.p, RenderModes(tc.p), GraphicsBackends(tc.p))
		}
		if SupportsCCDAffinity(tc.p) != (tc.p == WindowsNextProcess || tc.p == LinuxNextProcess) {
			t.Errorf("unexpected CCD support for process %d", tc.p)
		}
		cpu := NextCPURange(tc.p)
		if cpu.Min != 1 || cpu.Max != 6 || !slices.Equal(cpu.Choices, []int{1, 2, 4, 6}) {
			t.Errorf("process %d: %+v", tc.p, cpu)
		}
	}
}
