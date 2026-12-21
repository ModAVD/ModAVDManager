package playstore

import (
	"slices"
	"testing"
)

func TestParsePlayStoreRun(t *testing.T) {
	run := ParseRun("copied /product/a\r\nRESULT failed\n\nplay /product/a\nstaged /product/b.new\nstub hidden\npackage /x\nRESULT installed\n")
	if run.Result != ResultInstalled || len(run.Lines) != 5 || run.Ran {
		t.Fatalf("%+v", run)
	}
	if got := FileLines(run.Lines); !slices.Equal(got, []string{"play /product/a", "staged /product/b.new", "stub hidden", "package /x"}) {
		t.Errorf("FileLines %q", got)
	}
	if ParseRun("error: closed").Result != "" {
		t.Error("a result without RESULT")
	}
}
