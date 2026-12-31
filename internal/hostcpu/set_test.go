package hostcpu

import (
	"slices"
	"testing"
)

func TestProcessorSet(t *testing.T) {
	var a, b Set
	want := []int{0, 62, 63, 64, 65, 127, 128, 1023}
	for _, i := range want {
		a.Add(i)
	}
	for _, i := range []int{64, 1022, 1023} {
		b.Add(i)
	}
	if a.Has(-1) || a.Has(1024) || !a.Has(64) || a.Count() != len(want) || a.First() != 0 || b.First() != 64 ||
		!slices.Equal(slices.Collect(a.CPUs), want) || a.String() != "0,62-65,127-128,1023" {
		t.Fatal(a)
	}
	if a.Intersect(b).String() != "64,1023" || a.Union(b).String() != "0,62-65,127-128,1022-1023" || (Set{}).First() != -1 {
		t.Fatal(a, b)
	}
}
