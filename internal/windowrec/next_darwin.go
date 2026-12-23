//go:build darwin && cgo

package windowrec

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"

	"modavd/internal/root"
)

// DecodeNext accepts only v1 records published by WriteNext. A canonical
// round trip rejects duplicate keys, unrelated fields and ambiguous IDs.
// The older Windows and Linux formats still use Read.
func DecodeNext(data []byte) (Record, bool) {
	if len(data) > 1024 {
		return Record{}, false
	}
	var rec Record
	if json.Unmarshal(data, &rec) != nil || rec.PID == 0 || rec.Created == 0 || rec.Protocol != 1 {
		return Record{}, false
	}
	canonical, err := json.Marshal(rec)
	if err != nil || !bytes.Equal(data, canonical) {
		return Record{}, false
	}
	return rec, true
}

// WriteNext publishes a private record and syncs the directory before
// allowing Commit. The caller serializes replacements per instance.
func WriteNext(r *root.Root, i int, rec Record) error {
	path := Path(r, i)
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".window-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
