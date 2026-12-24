package boot

import (
	"modavd/internal/avd"
	"modavd/internal/bootcount"
	"modavd/internal/engine"
	"modavd/internal/jsonord"
)

// CountOf reads what is counted of an instance: its own encryption mode, not what a new one would get.
func CountOf(kind engine.Kind, meta *jsonord.Obj, result string) (bootcount.Boot, bool) {
	b := bootcount.Boot{Encrypted: avd.DataEncryptionMeta(meta) != avd.DataEncryptionNone, Result: result}
	switch kind {
	case engine.Classic:
		b.Android = "14"
	case engine.Next:
		b.Android = "17"
	default:
		return b, false
	}
	return b, true
}
