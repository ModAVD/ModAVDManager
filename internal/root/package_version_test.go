package root

import (
	"slices"
	"testing"
)

func TestPackageVersionOrder(t *testing.T) {
	order := []string{"0.61.9", "0.62.0-beta.1", "0.62.0-beta.2", "0.62.0-beta.10", "0.62.0", "0.62.1-beta.1", "0.62.1", "0.100.0-beta.1", "1.0.0"}
	var versions []PackageVersion
	for _, text := range order {
		v, ok := ParseVersion(text)
		if !ok || v.Display() != text || v.String() != "v"+text {
			t.Fatalf("ParseVersion(%q) = %v, %v", text, v, ok)
		}
		versions = append(versions, v)
	}
	for i, a := range versions {
		for j, b := range versions {
			if a.Less(b) != (i < j) {
				t.Errorf("%s < %s = %v", order[i], order[j], a.Less(b))
			}
		}
	}
	beta := versions[slices.Index(order, "0.62.0-beta.10")]
	if !beta.Preview() || beta.Release().Preview() || beta.Release().Display() != "0.62.0" {
		t.Errorf("the release of %s: %s", beta.Display(), beta.Release().Display())
	}
}
