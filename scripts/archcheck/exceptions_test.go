package archcheck

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const exceptionFile = "testdata/exceptions.tsv"

// Each section documents why rows exist and when to move them. Platform
// counts are independent because even a shared method can resolve through
// different receiver aliases in the three builds.
func readLimits(target string, data string) (map[site]int, error) {
	column := slices.Index([]string{"darwin", "linux", "windows"}, target)
	if column < 0 {
		return nil, fmt.Errorf("unknown target %q", target)
	}
	limits := map[site]int{}
	section := false
	for i, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			stage, reason, ok := strings.Cut(line, "] ")
			if !ok || strings.TrimSpace(reason) == "" || !slices.Contains([]string{"[N2", "[N3", "[N4", "[N5", "[R1", "[adapter"}, stage) {
				return nil, fmt.Errorf("%s:%d: invalid stage or missing reason", exceptionFile, i+1)
			}
			section = true
			continue
		}
		row := strings.Split(line, "\t")
		if !section || len(row) != 6 || row[0] == "" || row[1] == "" || row[2] == "" {
			return nil, fmt.Errorf("%s:%d: expected a reviewed file, caller, symbol and three counts", exceptionFile, i+1)
		}
		s := site{row[0], row[1], row[2]}
		if _, ok := limits[s]; ok {
			return nil, fmt.Errorf("%s:%d: duplicate %+v", exceptionFile, i+1, s)
		}
		var counts [3]int
		for j, v := range row[3:] {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("%s:%d: invalid count %q", exceptionFile, i+1, v)
			}
			counts[j] = n
		}
		if counts == [3]int{} {
			return nil, fmt.Errorf("%s:%d: remove unused entry", exceptionFile, i+1)
		}
		limits[s] = counts[column]
	}
	return limits, nil
}

func compareLimits(limits map[site]int, findings []finding) error {
	actual := map[site]int{}
	var problems []string
	for _, f := range findings {
		actual[f.site]++
		if actual[f.site] > limits[f.site] {
			problems = append(problems, fmt.Sprintf("%s:%d: %s -> %s (%s), allowed %d", f.file, f.line, f.caller, f.symbol, f.rule, limits[f.site]))
		}
	}
	for s, want := range limits {
		if got := actual[s]; got < want {
			problems = append(problems, fmt.Sprintf("%s: %s -> %s now occurs %d times, lower %d in %s", s.file, s.caller, s.symbol, got, want, exceptionFile))
		}
	}
	if len(problems) == 0 {
		return nil
	}
	slices.Sort(problems)
	return fmt.Errorf("%s", strings.Join(problems, "\n"))
}

func checkExceptions(target string, findings []finding) error {
	data, err := os.ReadFile(exceptionFile)
	if err != nil {
		return err
	}
	limits, err := readLimits(target, string(data))
	if err != nil {
		return err
	}
	return compareLimits(limits, findings)
}

func TestExactExceptions(t *testing.T) {
	const row = "file.go\tfirst\truntime.GOOS\t1\t0\t2\n"
	const section = "[N2] Existing SDK decision.\n"
	limits, err := readLimits("darwin", section+row)
	if err != nil {
		t.Fatal(err)
	}
	hit := finding{site{"file.go", "first", "runtime.GOOS"}, 7, "business -> host probe"}
	if err := compareLimits(limits, []finding{hit}); err != nil {
		t.Fatal(err)
	}
	moved := hit
	moved.caller = "second"
	for _, hits := range [][]finding{nil, {hit, hit}, {moved}} {
		if err := compareLimits(limits, hits); err == nil {
			t.Fatalf("accepted a stale, increased or transferred exception: %v", hits)
		}
	}
	for _, bad := range []string{row, section + row + row, "[N3]\n" + row, section + strings.Replace(row, "1", "-1", 1)} {
		if _, err := readLimits("linux", bad); err == nil {
			t.Fatalf("accepted invalid exception %q", bad)
		}
	}
}
