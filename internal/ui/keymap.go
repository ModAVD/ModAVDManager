package ui

import (
	"encoding/json"
	"net/http"
	"net/url"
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

func (s *server) handleRecordingPreview(w http.ResponseWriter, r *http.Request) {
	lib, err := keymap.DecodeRecordings(r.Body)
	if err == nil && r.Pattern == "POST /api/keymap/recordings/macro" {
		x, err := keymap.RecordingMacro(lib)
		writeKeymap(w, x, err)
		return
	}
	writeKeymap(w, lib, err)
}

func (s *server) handleRecordings(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		lib, err := keymap.LoadRecordings(s.root, i)
		writeKeymap(w, lib, err)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	expected, parseErr := strconv.ParseInt(q.Get("revision"), 10, 64)
	if err != nil || parseErr != nil || expected < 0 || len(q) != 1 || len(q["revision"]) != 1 {
		writeError(w, errs.New(errs.InvalidArgument, "录制库版本无效"))
		return
	}
	lib, err := keymap.DecodeRecordings(r.Body)
	if err != nil {
		writeError(w, err)
		return
	}
	release, err := s.beginInstanceAction(kindSettings, i)
	if err != nil {
		writeError(w, err)
		return
	}
	defer release()
	saved, err := keymap.SaveRecordings(detached(r), s.root, i, expected, lib)
	writeKeymap(w, saved, err)
}

func (s *server) handleKeymapMacroBackups(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	if revision := r.PathValue("revision"); revision != "" {
		x, err := keymap.ExportBackupMacros(s.root, i, revision, "")
		writeKeymap(w, x, err)
		return
	}
	revisions, err := keymap.MacroBackups(s.root, i)
	writeKeymap(w, revisions, err)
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
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["profile"]) > 1 || len(q["revision"]) > 1 || q.Has("profile") && q.Get("profile") == "" {
		writeError(w, errs.New(errs.InvalidArgument, "请重新确认导出范围"))
		return
	}
	if q.Has("revision") && q.Get("revision") != strconv.FormatInt(doc.Revision, 10) {
		writeError(w, errs.New(errs.Busy, "来源实例的方案已变化，请重新选择"))
		return
	}
	if q.Has("macro") {
		if q.Has("profile") || len(q["macro"]) != 1 {
			writeError(w, errs.New(errs.InvalidArgument, "请重新确认导出范围"))
			return
		}
		exchange, err := keymap.ExportMacro(doc, q.Get("macro"))
		writeKeymap(w, exchange, err)
		return
	}
	exchange, err := keymap.Export(doc, q.Get("profile"))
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

// Use the same strict decoder as import. A preview never writes an instance.
func (s *server) handleKeymapNativePreview(w http.ResponseWriter, r *http.Request) {
	exchange, err := keymap.DecodeExchange(r.Body)
	writeKeymap(w, exchange, err)
}

func (s *server) handleKeymapMacroPreview(w http.ResponseWriter, r *http.Request) {
	preview, err := keymap.PreviewLDPlayerMacro(r.Body)
	writeKeymap(w, preview, err)
}

func (s *server) parseKeymapVendor(r *http.Request, importing bool) (keymap.VendorPreview, error) {
	q := r.URL.Query()
	opts, err := keymap.ParseVendorOptions(q.Get("vendor"), q.Get("width"), q.Get("height"), q.Get("rotation"), q.Get("keyboardLayout"))
	if err != nil {
		return keymap.VendorPreview{}, err
	}
	selection := keymap.VendorSelection{
		Install: q.Get("sourceInstall"), Index: q.Get("sourceIndex"), File: q.Get("sourceFile"), Hash: q.Get("sourceHash"),
	}
	if r.PathValue("i") != "" && (!importing || q.Has("candidateHash")) {
		opts.OfferDrafts = !importing
		i, err := parseIndex(r.PathValue("i"))
		if err != nil {
			return keymap.VendorPreview{}, err
		}
		if importing && q.Get("candidateHash") == "" {
			return keymap.VendorPreview{}, errs.New(errs.InvalidArgument, "缺少预览候选校验值")
		}
		return selection.PreviewForInstance(r.Body, opts, s.root, i, importing, q.Get("candidateHash"))
	}
	return selection.Preview(r.Body, opts, importing)
}

func (s *server) handleKeymapVendorPreview(w http.ResponseWriter, r *http.Request) {
	preview, err := s.parseKeymapVendor(r, false)
	writeKeymap(w, preview, err)
}

func (s *server) handleKeymapVendorDraft(w http.ResponseWriter, r *http.Request) {
	// URL.Query silently drops malformed values. Never save a partial selection.
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["draftHash"]) != 1 || len(q["allowPartial"]) > 1 ||
		q.Has("macros") && (len(q["macros"]) != 1 || q.Get("macros") != "1") {
		writeError(w, errs.New(errs.InvalidArgument, "请重新确认改写选项"))
		return
	}
	var selected []int
	for _, value := range q["rewrite"] {
		n, err := strconv.Atoi(value)
		if err != nil {
			writeError(w, errs.New(errs.InvalidArgument, "要改写的操作编号无效"))
			return
		}
		selected = append(selected, n)
	}
	preview, err := s.parseKeymapVendor(r, false)
	if err != nil {
		writeError(w, err)
		return
	}
	export := preview.DraftExchange
	if q.Has("macros") {
		export = preview.DraftMacros
	}
	x, err := export(q.Get("draftHash"), selected, q.Get("allowPartial") == "1")
	writeKeymap(w, x, err)
}

func (s *server) handleKeymapCapabilities(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	caps, err := keymap.CapabilitiesFor(s.root, i)
	writeKeymap(w, caps, err)
}

func (s *server) handleKeymapVendorSources(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	list, err := keymap.ListVendorSources(q.Get("vendor"), q.Get("sourceInstall"), q.Get("sourceIndex"))
	writeKeymap(w, list, err)
}

func (s *server) handleKeymapWrite(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	restore := r.Pattern == "POST /api/instances/{i}/keymap/restore-v1"
	undo := r.Pattern == "POST /api/instances/{i}/keymap/undo-replace"
	replace := r.Pattern == "POST /api/instances/{i}/keymap/replace"
	disabled := restore && len(q["disabled"]) == 1 && q.Get("disabled") == "1"
	if disabled {
		q.Del("disabled")
	}
	if err != nil || len(q["revision"]) != 1 || ((restore || undo) && (len(q) != 1 || r.ContentLength != 0)) ||
		q.Has("disabled") ||
		(replace && (q.Has("vendor") || len(q["profile"]) != 1 || q.Get("profile") == "")) || (!replace && q.Has("profile")) ||
		(q.Has("upgrade") && (q.Has("vendor") || len(q["upgrade"]) != 1 || q.Get("upgrade") != "2")) {
		writeError(w, errs.New(errs.InvalidArgument, "请重新确认导入选项"))
		return
	}
	options := keymap.WriteOptions{Upgrade: q.Has("upgrade")}
	expected, err := strconv.ParseInt(q.Get("revision"), 10, 64)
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
	if restore || undo {
		revert := keymap.RestoreV1
		if undo {
			revert = keymap.UndoReplacement
		} else if disabled {
			revert = keymap.RestoreV1Disabled
		}
		doc, err := revert(detached(r), s.root, i, expected)
		writeKeymap(w, doc, err)
		return
	}
	if r.Method == http.MethodPost {
		exchange, err := s.keymapExchangeForImport(r)
		if err != nil {
			writeError(w, err)
			return
		}
		var doc keymap.Document
		if replace {
			doc, err = options.Replace(detached(r), s.root, i, expected, q.Get("profile"), exchange)
		} else {
			doc, err = options.Import(detached(r), s.root, i, expected, exchange)
		}
		writeKeymap(w, doc, err)
		return
	}
	draft, err := keymap.DecodeDraft(r.Body)
	if err != nil {
		writeError(w, err)
		return
	}
	doc, err := options.Save(detached(r), s.root, i, expected, draft)
	writeKeymap(w, doc, err)
}

func (s *server) keymapExchangeForImport(r *http.Request) (keymap.Exchange, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["allowPartial"]) > 1 || len(q["candidateHash"]) > 1 {
		return keymap.Exchange{}, errs.New(errs.InvalidArgument, "请重新确认导入选项")
	}
	if q.Has("rewrite") || q.Has("draftHash") || q.Has("macros") {
		return keymap.Exchange{}, errs.New(errs.InvalidArgument, "改写的操作只能另存为方案文件")
	}
	if !q.Has("vendor") {
		return keymap.DecodeExchange(r.Body)
	}
	preview, err := s.parseKeymapVendor(r, true)
	if err != nil {
		return keymap.Exchange{}, err
	}
	return preview.Importable(q.Get("allowPartial") == "1")
}
