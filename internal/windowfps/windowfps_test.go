package windowfps

import (
	"modavd/internal/jsonord"
	"reflect"
	"testing"
)

func TestPreferenceAndEnvironment(t *testing.T) {
	env := []string{"PATH=original", "modavd_show_fps=1", "MODAVD_SHOW_FPS=1"}
	meta := jsonord.NewObject().Obj()
	if Enabled(nil) || Enabled(meta) {
		t.Fatal("unset preference must be off")
	}
	if got := Environment(env, false); !reflect.DeepEqual(got, []string{"PATH=original", "MODAVD_SHOW_FPS=0"}) {
		t.Fatalf("disabled environment = %v", got)
	}
	meta.Set(MetaKey, jsonord.NewBool(true))
	if !Enabled(meta) {
		t.Fatal("enabled preference ignored")
	}
	if got := Environment(env, Enabled(meta)); !reflect.DeepEqual(got, []string{"PATH=original", "MODAVD_SHOW_FPS=1"}) {
		t.Fatalf("enabled environment = %v", got)
	}
	if env[1] != "modavd_show_fps=1" {
		t.Fatal("changed inherited environment in place")
	}
}
