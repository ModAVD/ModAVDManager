package ui

import (
	"encoding/json"
	"net/http"
	"strconv"

	"modavd/internal/errs"
	"modavd/internal/keymap"
)

// Profile names and bindings are user data. Preserve them across GUI round trips in every locale.
func writeKeymap(w http.ResponseWriter, data any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(data)
}

func (s *server) handleKeymapGet(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	doc, err := keymap.Load(s.root, i)
	writeKeymap(w, doc, err)
}

func (s *server) handleKeymapExport(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	doc, err := keymap.Load(s.root, i)
	if err != nil {
		writeError(w, err)
		return
	}
	exchange, err := keymap.Export(doc, r.URL.Query().Get("profile"))
	writeKeymap(w, exchange, err)
}

func (s *server) handleKeymapDraftExport(w http.ResponseWriter, r *http.Request) {
	doc, err := keymap.DecodeDraft(r.Body)
	if err != nil {
		writeError(w, err)
		return
	}
	exchange, err := keymap.Export(doc, "")
	writeKeymap(w, exchange, err)
}

func (s *server) handleKeymapWrite(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	expected, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
	if err != nil || expected < 0 || expected > keymap.MaxRevision {
		writeError(w, errs.New(errs.InvalidArgument, "缺少有效的按键方案版本号"))
		return
	}
	release, err := s.beginInstanceAction(kindSettings, i)
	if err != nil {
		writeError(w, err)
		return
	}
	defer release()
	if r.Method == http.MethodPost {
		exchange, err := keymap.DecodeExchange(r.Body)
		if err != nil {
			writeError(w, err)
			return
		}
		doc, err := keymap.Import(detached(r), s.root, i, expected, exchange)
		writeKeymap(w, doc, err)
		return
	}
	draft, err := keymap.DecodeDraft(r.Body)
	if err != nil {
		writeError(w, err)
		return
	}
	doc, err := keymap.Save(detached(r), s.root, i, expected, draft)
	writeKeymap(w, doc, err)
}
