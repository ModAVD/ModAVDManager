//go:build windows

package cli

import (
	"modavd/internal/errs"
	"modavd/internal/testutil"
	"testing"
)

func TestBuildCreateRequestOptionalMT(t *testing.T) {
	withFakeMemory(t)
	req, err := buildCreateRequest(mustParse(t, "create"))
	if err != nil || req.PreinstallMTAPK != "" {
		t.Fatalf("default %v %v", req, err)
	}
	path := testutil.ManifestAPK(t, "local.apk", "bin.mt.plus")
	for _, args := range [][]string{{"create", "--preinstall-mt-apk", path}, {"create", "--count", "2", "--preinstall-mt-apk", path}, {"create", "--resume", "3", "--preinstall-mt-apk", path}} {
		req, err = buildCreateRequest(mustParse(t, args...))
		if err != nil || req.PreinstallMTAPK != path {
			t.Fatalf("%v: %v %v", args, req, err)
		}
	}
	wrong := testutil.ManifestAPK(t, "MT.apk", "example.not.mt")
	if _, err = buildCreateRequest(mustParse(t, "create", "--preinstall-mt-apk", wrong)); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("invalid MT identity: %v", err)
	}
}
