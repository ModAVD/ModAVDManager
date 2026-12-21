//go:build (darwin && arm64 && cgo) || (linux && amd64)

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

// Validate the entire document, including extensions that will survive a
// rewrite. encoding/json alone accepts duplicate names and repairs bad UTF-8.
func checkJSON(data []byte) error {
	if !utf8.Valid(data) {
		return ErrInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var value func(int) error
	value = func(depth int) error {
		if depth > 128 {
			return ErrInvalid
		}
		tok, err := dec.Token()
		if err != nil {
			return ErrInvalid
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			seen := map[string]bool{}
			for dec.More() {
				if tok == json.Delim('{') {
					key, err := dec.Token()
					name, ok := key.(string)
					if err != nil || !ok || seen[name] {
						return ErrInvalid
					}
					seen[name] = true
				}
				if err := value(depth + 1); err != nil {
					return err
				}
			}
			if _, err := dec.Token(); err != nil {
				return ErrInvalid
			}
		}
		return nil
	}
	if err := value(0); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return ErrInvalid
	}
	return nil
}

type extensions map[string]json.RawMessage
type fields map[string]any

// Use the same exact, case-sensitive field names on both paths. All fields
// are required, and only pointers to nullable values admit an explicit null.
func (x *extensions) read(data []byte, f fields) error {
	var raw extensions
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return ErrInvalid
	}
	for k, dst := range f {
		b, ok := raw[k]
		if !ok {
			return fmt.Errorf("%w: missing %s", ErrInvalid, k)
		}
		if string(b) == "null" {
			switch dst.(type) {
			case **Ref, **string, **Pending, **Recovery:
			default:
				return fmt.Errorf("%w: null %s", ErrInvalid, k)
			}
		}
		if err := json.Unmarshal(b, dst); err != nil {
			return fmt.Errorf("%w: %s", ErrInvalid, k)
		}
		delete(raw, k)
	}
	*x = raw
	return nil
}

func (x extensions) write(f fields) ([]byte, error) {
	for k, v := range x {
		if _, known := f[k]; !known {
			f[k] = v
		}
	}
	return json.Marshal(f)
}

// Only a positively identified v1 record is eligible for reconstruction.
func schema(data []byte) error {
	if len(data) > maxRecord || checkJSON(data) != nil {
		return ErrInvalid
	}
	var m extensions
	if json.Unmarshal(data, &m) != nil {
		return ErrInvalid
	}
	v := m["schema_version"]
	if len(v) == 0 || v[0] < '0' || v[0] > '9' {
		return ErrInvalid
	}
	if string(v) != "1" {
		return ErrUpgrade
	}
	return nil
}

type Ref struct {
	ID, ManagerID, CoreID string
	extra                 extensions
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
func (r *Ref) fields() fields {
	return fields{"id": &r.ID, "manager_id": &r.ManagerID, "core_id": &r.CoreID}
}
func (r Ref) MarshalJSON() ([]byte, error) { return r.extra.write(r.fields()) }
func (r *Ref) UnmarshalJSON(b []byte) error {
	if r.extra.read(b, r.fields()) != nil || !r.valid() {
		return ErrInvalid
	}
	return nil
}

type Pending struct {
	OperationID, Kind string
	Candidate         Ref
	Attempts          int
	AttemptID         *string
	extra             extensions
}

func (p *Pending) fields() fields {
	return fields{"operation_id": &p.OperationID, "kind": &p.Kind, "candidate": &p.Candidate, "attempts_started": &p.Attempts, "attempt_id": &p.AttemptID}
}
func (p Pending) MarshalJSON() ([]byte, error) { return p.extra.write(p.fields()) }
func (p *Pending) UnmarshalJSON(b []byte) error {
	if p.extra.read(b, p.fields()) != nil || !uuid.MatchString(p.OperationID) || (p.Kind != "upgrade" && p.Kind != "rollback") ||
		p.Attempts < 0 || p.Attempts > maxAttempts || (p.Attempts == 0) != (p.AttemptID == nil) || (p.AttemptID != nil && !uuid.MatchString(*p.AttemptID)) {
		return ErrInvalid
	}
	return nil
}

type Recovery struct {
	RoundID  string
	Attempts int
	extra    extensions
}

func (r *Recovery) fields() fields {
	return fields{"round_id": &r.RoundID, "attempts_started": &r.Attempts}
}
func (r Recovery) MarshalJSON() ([]byte, error) { return r.extra.write(r.fields()) }
func (r *Recovery) UnmarshalJSON(b []byte) error {
	if r.extra.read(b, r.fields()) != nil || !uuid.MatchString(r.RoundID) || r.Attempts < 0 || r.Attempts > maxRecovery {
		return ErrInvalid
	}
	return nil
}

type Fault struct {
	GenerationID, Source, Reason string
	extra                        extensions
}

func (f *Fault) fields() fields {
	return fields{"generation_id": &f.GenerationID, "source": &f.Source, "reason": &f.Reason}
}
func (f Fault) MarshalJSON() ([]byte, error) { return f.extra.write(f.fields()) }
func (f *Fault) UnmarshalJSON(b []byte) error {
	if f.extra.read(b, f.fields()) != nil || !digest.MatchString(f.GenerationID) || (f.Source != "active" && f.Source != "trial") || !reasonCode.MatchString(f.Reason) {
		return ErrInvalid
	}
	return nil
}

type State struct {
	Schema                                int
	RecordID                              string
	Active, LastKnownGood, PreviousStable *Ref
	CommitID                              *string
	Pending                               *Pending
	Recovery                              *Recovery
	Bad                                   []Fault
	extra                                 extensions
}

func (s *State) fields() fields {
	return fields{"schema_version": &s.Schema, "record_id": &s.RecordID, "active": &s.Active,
		"active_commit_id": &s.CommitID, "last_known_good": &s.LastKnownGood, "previous_stable": &s.PreviousStable,
		"pending": &s.Pending, "recovery": &s.Recovery, "bad": &s.Bad}
}
func (s State) MarshalJSON() ([]byte, error) { return s.extra.write(s.fields()) }
func (s *State) UnmarshalJSON(b []byte) error {
	if err := s.extra.read(b, s.fields()); err != nil {
		return err
	}
	if s.Schema != 1 || !uuid.MatchString(s.RecordID) || (s.Active == nil) != (s.CommitID == nil) || (s.Active == nil) != (s.LastKnownGood == nil) {
		return ErrInvalid
	}
	if s.Active != nil && (!uuid.MatchString(*s.CommitID) || s.Active.ID != s.LastKnownGood.ID) {
		return ErrInvalid
	}
	if s.PreviousStable != nil && (s.Active == nil || s.PreviousStable.ID == s.Active.ID) {
		return ErrInvalid
	}
	if p := s.Pending; p != nil && p.Kind == "rollback" && (s.Recovery == nil || s.Recovery.Attempts < p.Attempts) {
		return ErrInvalid
	}
	seen := map[string]bool{}
	for _, f := range s.Bad {
		if seen[f.GenerationID] {
			return ErrInvalid
		}
		seen[f.GenerationID] = true
	}
	return nil
}

func (s *State) bad(id string) bool {
	for _, f := range s.Bad {
		if f.GenerationID == id {
			return true
		}
	}
	return false
}

type Checkpoint struct {
	Schema        int
	CommitID      string
	LastKnownGood Ref
	extra         extensions
}

func (c *Checkpoint) fields() fields {
	return fields{"schema_version": &c.Schema, "active_commit_id": &c.CommitID, "last_known_good": &c.LastKnownGood}
}
func (c Checkpoint) MarshalJSON() ([]byte, error) { return c.extra.write(c.fields()) }
func (c *Checkpoint) UnmarshalJSON(b []byte) error {
	if c.extra.read(b, c.fields()) != nil || c.Schema != 1 || !uuid.MatchString(c.CommitID) {
		return ErrInvalid
	}
	return nil
}
