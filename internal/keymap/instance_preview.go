package keymap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"slices"

	"modavd/internal/avd"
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
	// Omitted rows are outside candidateHash. Bind the separate draft to the
	// entire input, including rows with no compatible binding. Installed
	// sources already carry a content hash in the preview.
	opts.OfferDrafts = opts.OfferDrafts && !importing && opts.Source == VendorLDPlayer
	digest := sha256.New()
	if opts.OfferDrafts && s == (VendorSelection{}) {
		in = io.TeeReader(in, digest)
	}
	preview, err := s.Preview(in, opts, importing)
	if err != nil {
		return VendorPreview{}, err
	}
	if preview.Candidate != nil {
		data, err := json.Marshal(preview.Candidate)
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
		if err := json.NewEncoder(digest).Encode([]any{index, s, opts, preview}); err != nil {
			return VendorPreview{}, err
		}
		preview.DraftHash = hex.EncodeToString(digest.Sum(nil))
	}
	return preview, nil
}
