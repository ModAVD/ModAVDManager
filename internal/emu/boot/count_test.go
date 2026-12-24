package boot

import (
	"testing"

	"modavd/internal/avd"
	"modavd/internal/bootcount"
	"modavd/internal/engine"
	"modavd/internal/jsonord"
)

func TestBootCountOf(t *testing.T) {
	plain := jsonord.NewObject().Obj()
	plain.Set(avd.DataEncryptionKey, jsonord.NewString(avd.DataEncryptionNone))
	for _, c := range []struct {
		kind engine.Kind
		meta *jsonord.Obj
		want bootcount.Boot
		ok   bool
	}{
		{engine.Classic, nil, bootcount.Boot{Android: "14", Encrypted: true, Result: "ok"}, true},
		{engine.Next, nil, bootcount.Boot{Android: "17", Encrypted: true, Result: "ok"}, true},
		{engine.Next, plain, bootcount.Boot{Android: "17", Result: "ok"}, true},
		{engine.Unknown, nil, bootcount.Boot{Encrypted: true, Result: "ok"}, false},
	} {
		if got, ok := CountOf(c.kind, c.meta, "ok"); got != c.want || ok != c.ok {
			t.Errorf("%s: %+v %v", c.kind, got, ok)
		}
	}
}
