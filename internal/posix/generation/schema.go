//go:build darwin || linux

// Package generation owns selection, trial and recovery of per-user Manager and Core pairs.
package generation

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	maxRecord   = 1 << 20
	maxAttempts = 2
	maxRecovery = 4
)

var (
	ErrUpgrade     = errors.New("full_upgrade_required")
	ErrInvalid     = errors.New("invalid_record")
	ErrBlocked     = errors.New("boot_blocked")
	ErrBusy        = errors.New("busy")
	ErrStale       = errors.New("stale_operation")
	ErrUnconfirmed = errors.New("write_unconfirmed")
	ErrFaultWrite  = errors.New("fault_record_failed")
	ErrRejected    = errors.New("candidate_rejected")

	uuid       = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
	digest     = regexp.MustCompile("^[0-9a-f]{64}$")
	reasonCode = regexp.MustCompile("^[a-z][a-z0-9_]{0,63}$")
)

func newID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func hash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// An empty record name checks only whether damaged bytes unambiguously
// identify v1. Named records must also preserve required fields, spelling
// and counters. decodeRecord rejects unknown fields and invalid values.
func schema(data []byte, record string) error {
	if len(data) > maxRecord || !utf8.Valid(data) {
		return ErrInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var version json.Number
	invalid := false
	var value func(int, string) error
	value = func(depth int, key string) error {
		if depth > 32 {
			return ErrInvalid
		}
		tok, err := dec.Token()
		if err != nil {
			return ErrInvalid
		}
		if depth == 1 && key == "schema_version" {
			version, _ = tok.(json.Number)
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			seen := map[string]bool{}
			for dec.More() {
				name := ""
				if tok == json.Delim('{') {
					k, err := dec.Token()
					var ok bool
					name, ok = k.(string)
					if err != nil || !ok || seen[name] {
						return ErrInvalid
					}
					if name != strings.ToLower(name) {
						invalid = true
					}
					seen[name] = true
				}
				if err := value(depth+1, name); err != nil {
					return err
				}
			}
			if _, err := dec.Token(); err != nil {
				return ErrInvalid
			}
			// Nullable state fields must be explicit. Otherwise a truncated
			// document could silently drop a pending operation or fallback.
			if depth == 0 && record == activeFile {
				for _, name := range []string{"active", "active_commit_id", "last_known_good", "previous_stable", "pending", "recovery"} {
					if !seen[name] {
						invalid = true
					}
				}
			}
			// An omitted or null counter must not reset a trial budget.
			if (key == "pending" && !seen["attempt_id"]) || ((key == "pending" || key == "recovery") && !seen["attempts_started"]) {
				invalid = true
			}
		case nil:
			switch key {
			case "active", "active_commit_id", "last_known_good", "previous_stable", "pending", "recovery", "attempt_id":
			default:
				invalid = true
			}
		}
		return nil
	}
	if err := value(0, ""); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF || version == "" {
		return ErrInvalid
	}
	if version != "1" {
		return ErrUpgrade
	}
	if record != "" && invalid {
		return ErrInvalid
	}
	return nil
}

type Ref struct {
	ID        string `json:"id"`
	ManagerID string `json:"manager_id"`
	CoreID    string `json:"core_id"`
}

func NewRef(manager, core string) (Ref, error) {
	if !digest.MatchString(manager) || !digest.MatchString(core) {
		return Ref{}, ErrInvalid
	}
	return Ref{ID: hash([]byte("modavd-generation-v1\n" + manager + "\n" + core + "\n")), ManagerID: manager, CoreID: core}, nil
}
func (r Ref) valid() bool {
	want, err := NewRef(r.ManagerID, r.CoreID)
	return err == nil && r.ID == want.ID
}

type pendingTrial struct {
	OperationID string  `json:"operation_id"`
	Kind        string  `json:"kind"`
	Candidate   Ref     `json:"candidate"`
	AttemptID   *string `json:"attempt_id"`
	Attempts    int     `json:"attempts_started"`
}
type recoveryRound struct {
	RoundID  string `json:"round_id"`
	Attempts int    `json:"attempts_started"`
}
type fault struct {
	GenerationID string `json:"generation_id"`
	Source       string `json:"source"`
	Reason       string `json:"reason"`
}
type state struct {
	Schema         int            `json:"schema_version"`
	RecordID       string         `json:"record_id"`
	Active         *Ref           `json:"active"`
	CommitID       *string        `json:"active_commit_id"`
	LastKnownGood  *Ref           `json:"last_known_good"`
	PreviousStable *Ref           `json:"previous_stable"`
	Pending        *pendingTrial  `json:"pending"`
	Recovery       *recoveryRound `json:"recovery"`
	Bad            []fault        `json:"bad"`
}

type checkpoint struct {
	Schema        int    `json:"schema_version"`
	CommitID      string `json:"active_commit_id"`
	LastKnownGood Ref    `json:"last_known_good"`
}

func (c *checkpoint) valid() bool {
	return c.Schema == 1 && uuid.MatchString(c.CommitID) && c.LastKnownGood.valid()
}

func (s *state) valid() bool {
	if s.Schema != 1 || !uuid.MatchString(s.RecordID) || s.Bad == nil || (s.Active == nil) != (s.CommitID == nil) || (s.Active == nil) != (s.LastKnownGood == nil) {
		return false
	}
	if s.Active != nil && (!uuid.MatchString(*s.CommitID) || !s.Active.valid() || *s.Active != *s.LastKnownGood) {
		return false
	}
	if p := s.PreviousStable; p != nil && (!p.valid() || s.Active == nil || p.ID == s.Active.ID) {
		return false
	}
	if r := s.Recovery; r != nil && (!uuid.MatchString(r.RoundID) || r.Attempts < 0 || r.Attempts > maxRecovery) {
		return false
	}
	if p := s.Pending; p != nil {
		if !p.Candidate.valid() || !uuid.MatchString(p.OperationID) || (p.Kind != "upgrade" && p.Kind != "rollback") ||
			p.Attempts < 0 || p.Attempts > maxAttempts || (p.Attempts == 0) != (p.AttemptID == nil) || (p.AttemptID != nil && !uuid.MatchString(*p.AttemptID)) {
			return false
		}
		if p.Kind == "rollback" && (s.Recovery == nil || s.Recovery.Attempts < p.Attempts) {
			return false
		}
	}
	seen := map[string]bool{}
	for _, f := range s.Bad {
		if seen[f.GenerationID] || !digest.MatchString(f.GenerationID) || (f.Source != "active" && f.Source != "trial") || !reasonCode.MatchString(f.Reason) {
			return false
		}
		seen[f.GenerationID] = true
	}
	return true
}

func (s *state) bad(id string) bool {
	for _, f := range s.Bad {
		if f.GenerationID == id {
			return true
		}
	}
	return false
}
