//go:build windows || (darwin && cgo) || (linux && amd64)

package host

import "testing"

func TestPhysicalMemory(t *testing.T) {
	total, available, err := PhysicalMemory()
	if err != nil || total < 256<<20 || available == 0 || available > total {
		t.Fatalf("total %d, available %d, %v", total, available, err)
	}
}
