package cli

import "testing"

func TestSetNextInstaller(t *testing.T) {
	for _, val := range []string{"auto", "installerx", "stock", "google"} {
		inv, pe := parseArgs([]string{"set", "3", "--next-installer", val})
		if pe != nil {
			t.Fatal(pe)
		}
		req, e := buildUpdateRequest(inv)
		if val == "google" {
			if e == nil {
				t.Fatal("accepted invalid value")
			}
			continue
		}
		if e != nil || req.NextInstaller == nil || *req.NextInstaller != val {
			t.Fatalf("%s: %+v %v", val, req, e)
		}
	}
}

func TestSetNextTranslator(t *testing.T) {
	for _, val := range []string{"auto", "google", "digitalis", "unsupported"} {
		inv, pe := parseArgs([]string{"set", "3", "--next-translator", val})
		if pe != nil {
			t.Fatal(pe)
		}
		req, e := buildUpdateRequest(inv)
		if val == "unsupported" {
			if e == nil {
				t.Fatal("accepted invalid value")
			}
			continue
		}
		if e != nil || req.NextTranslator == nil || *req.NextTranslator != val {
			t.Fatalf("%s: %+v %v", val, req, e)
		}
	}
}
