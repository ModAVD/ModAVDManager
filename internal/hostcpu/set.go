// Package hostcpu represents sets of logical processors shared by the host
// backends and the vCPU scheduler. No host discovery happens here.
package hostcpu

import (
	"math/bits"
	"strconv"
	"strings"
)

// MaxCPUs matches Linux's cpu_set_t on amd64. Windows uses the first
// word only and requires a single processor group.
const MaxCPUs = 1024

type Set [MaxCPUs / 64]uint64

type Cache struct {
	Size uint32 // bytes
	Mask Set
}

func (s Set) Empty() bool { return s == Set{} }

func (s Set) Has(id int) bool {
	return id >= 0 && id < MaxCPUs && s[id/64]&(1<<(id%64)) != 0
}

func (s *Set) Add(id int) {
	s[id/64] |= 1 << (id % 64)
}

func (s Set) Intersect(other Set) Set {
	for i := range s {
		s[i] &= other[i]
	}
	return s
}

func (s Set) Union(other Set) Set {
	for i := range s {
		s[i] |= other[i]
	}
	return s
}

func (s Set) Count() int {
	n := 0
	for _, word := range s {
		n += bits.OnesCount64(word)
	}
	return n
}

func (s Set) CPUs(yield func(int) bool) {
	for i, word := range s {
		for ; word != 0; word &= word - 1 {
			if !yield(i*64 + bits.TrailingZeros64(word)) {
				return
			}
		}
	}
}

func (s Set) First() int {
	for id := range s.CPUs {
		return id
	}
	return -1
}

// String uses the same compact range notation as Linux CPU lists.
func (s Set) String() string {
	var ranges []string
	end := -1
	for start := range s.CPUs {
		if start <= end {
			continue
		}
		end = start
		for s.Has(end + 1) {
			end++
		}
		text := strconv.Itoa(start)
		if start != end {
			text += "-" + strconv.Itoa(end)
		}
		ranges = append(ranges, text)
	}
	return strings.Join(ranges, ",")
}
