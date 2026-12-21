package keymap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"slices"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/root"
)

// Instance previews use the same detector as the final write. Pin the candidate
// reviewed by the wizard so an SDK change cannot silently add or drop a binding.
func (s VendorSelection) PreviewForInstance(in io.Reader, opts VendorOptions, r *root.Root, index int, importing bool, reviewed string) (VendorPreview, error) {
	if opts.Source == VendorLDPlayer {
		caps, err := CapabilitiesFor(r, index)
		if err != nil {
			return VendorPreview{}, err
		}
		opts.Capabilities = caps
	} else if _, err := avd.Get(r, index); err != nil {
		return VendorPreview{}, err
	}
	opts.OfferDrafts = opts.OfferDrafts && !importing && opts.Source == VendorLDPlayer
	target := opts.Capabilities.target
	next := target.Engine == engine.Next
	digest := sha256.New()
	if (next || opts.OfferDrafts) && s == (VendorSelection{}) {
		in = io.TeeReader(in, digest)
	}
	preview, err := s.Preview(in, opts, importing)
	if err != nil {
		return VendorPreview{}, err
	}
	preview.MacroDraft = opts.OfferDrafts && opts.Capabilities.canWriteMacros() &&
		slices.ContainsFunc(preview.Rows, func(row VendorRow) bool {
			return row.Rewrite != nil && row.Rewrite.Type == "sequence"
		})
	// A Next window can change which rewrites are offered without changing
	// any direct binding. Pin the entire source and window for both paths.
	// The installed-file hash is returned on preview and supplied on import.
	if next || opts.OfferDrafts {
		s.Hash = preview.SourceHash
		opts.OfferDrafts = false
		// The target pins launch and guest epoch. UI state such as editing
		// or typing does not affect what can be converted.
		opts.Capabilities.Runtime = nil
		if err := json.NewEncoder(digest).Encode([]any{index, s, opts, target}); err != nil {
			return VendorPreview{}, err
		}
	}
	if preview.Candidate != nil {
		var candidate any = preview.Candidate
		if next {
			candidate = []any{digest.Sum(nil), preview.Candidate}
		}
		data, err := json.Marshal(candidate)
		if err != nil {
			return VendorPreview{}, err
		}
		hash := sha256.Sum256(data)
		preview.CandidateHash = hex.EncodeToString(hash[:])
	}
	if reviewed != "" && reviewed != preview.CandidateHash {
		return VendorPreview{}, errs.New(errs.Busy, "可导入的键位已变化，请重新预览")
	}
	if slices.ContainsFunc(preview.Rows, func(row VendorRow) bool { return row.Rewrite != nil }) {
		if err := json.NewEncoder(digest).Encode(preview); err != nil {
			return VendorPreview{}, err
		}
		preview.DraftHash = hex.EncodeToString(digest.Sum(nil))
	}
	return preview, nil
}
