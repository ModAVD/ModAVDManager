package shutdown

import (
	"context"
	"errors"
	"slices"
	"testing"
)

const testNextID = "0023bfed-4357-4ef2-9bad-99f255c3074f"

type fakeNextGuest struct {
	ids              []string
	syncErr, killErr error
	events           []string
}

func (s *fakeNextGuest) GuestID(context.Context) (string, error) {
	s.events = append(s.events, "id")
	if len(s.ids) == 0 {
		return "", errors.New("server changed")
	}
	id := s.ids[0]
	s.ids = s.ids[1:]
	return id, nil
}
func (s *fakeNextGuest) Sync(context.Context) error {
	s.events = append(s.events, "sync")
	return s.syncErr
}
func (s *fakeNextGuest) EmuKill(context.Context) error {
	s.events = append(s.events, "emu kill")
	return s.killErr
}

func TestMacNextDrain(t *testing.T) {
	other := "338b367e-de5c-4adb-af14-cb3688adfd23"
	failed := errors.New("failure")
	for _, tc := range []struct {
		name                        string
		ids                         []string
		syncErr, commitErr, killErr error
		cancel, synced, dispatched  bool
		events                      []string
	}{
		{"unavailable", nil, nil, nil, nil, false, false, false, []string{"id"}},
		{"invalid guest", []string{"unverified"}, nil, nil, nil, false, false, false, []string{"id"}},
		{"changed guest", []string{other}, nil, nil, nil, false, false, false, []string{"id"}},
		{"failed sync", []string{testNextID}, failed, nil, nil, false, false, false, []string{"id", "sync"}},
		{"lost server", []string{testNextID}, nil, nil, nil, false, true, false, []string{"id", "sync", "id"}},
		{"guest changed during sync", []string{testNextID, other}, nil, nil, nil, false, true, false, []string{"id", "sync", "id"}},
		{"failed journal", []string{testNextID, testNextID}, nil, failed, nil, false, true, false, []string{"id", "sync", "id", "commit"}},
		{"canceled", []string{testNextID, testNextID}, nil, nil, nil, true, true, false, []string{"id", "sync", "id", "commit"}},
		{"console deadline requires observation", []string{testNextID, testNextID}, nil, nil, failed, false, true, true, []string{"id", "sync", "id", "commit", "emu kill"}},
		{"normal", []string{testNextID, testNextID}, nil, nil, nil, false, true, true, []string{"id", "sync", "id", "commit", "emu kill"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guest := &fakeNextGuest{ids: tc.ids, syncErr: tc.syncErr, killErr: tc.killErr}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			synced, err := DrainNext(ctx, 0, guest, testNextID, func(id string) error {
				guest.events = append(guest.events, "commit")
				if id != testNextID {
					t.Fatal("wrong guest")
				}
				if tc.cancel {
					cancel()
				}
				return tc.commitErr
			})
			if synced != tc.synced || (err == nil) != tc.dispatched || !slices.Equal(guest.events, tc.events) {
				t.Fatalf("synced=%t, err=%v, order=%v", synced, err, guest.events)
			}
		})
	}
}
