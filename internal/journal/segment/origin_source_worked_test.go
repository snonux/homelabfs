package segment

import (
	"context"
	"errors"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

func encodeFor(t *testing.T, r record.NormalRecord, sequence uint64, payload any) []byte {
	t.Helper()
	r.Sequence, r.Payload = sequence, payload
	raw, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Behind EndWork a stream takes what a recovery writes and nothing else, and a refusal closes nothing.
func TestEndWorkTakesOnlyWhatARecoveryWrites(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	r := originFixture()
	mkdirOrigin(t, sim, r.Stream)
	s, err := OpenOriginSource(t.Context(), sim, r.Stream, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	work := encodeFor(t, r, 1, r.Payload)
	if _, err := s.Append(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if err := s.EndWork(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(t.Context(), work); err != nil {
		t.Fatalf("a frame that is there already: %v", err)
	}
	more := encodeFor(t, r, 2, record.NormalFrontier{Stream: r.Stream, Received: 1, Durable: 1})
	if _, err := s.Append(t.Context(), more); !errors.Is(err, ErrWorkEnded) || s.Next() != 2 {
		t.Fatalf("work behind the seal: %v, and the next frame is %d", err, s.Next())
	}
	ref, err := record.NormalReference(work)
	if err != nil {
		t.Fatal(err)
	}
	original := encodeFor(t, r, 1, record.OriginCloseReport{Origin: r.Creator, Reporter: r.Creator, State: 2, LostRAM: true,
		Promise: record.TransitionPromise{Transition: id(20), PredecessorAuthority: ref.SHA256, RegistryRevision: 1, Epoch: 2, Term: 2, Exclusions: []record.NormalRef{ref}}})
	from, err := record.NormalReference(original)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(t.Context(), encodeFor(t, r, 2, record.ForwardedReport{Transition: id(20), Original: from, Frame: original})); err != nil {
		t.Fatalf("a report behind the seal: %v", err)
	}
}

func TestEndWorkWaitsForNobodyLongerThanItsContext(t *testing.T) {
	s := &OriginSource{}
	s.mu.Lock()
	defer s.mu.Unlock()
	over, end := context.WithCancel(t.Context())
	end()
	if err := s.EndWork(over); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// What a killed writer left unsynced is lost with the power, until SyncDirectory.
func TestSyncDirectoryKeepsWhatALookShows(t *testing.T) {
	for _, synced := range []bool{false, true} {
		sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
		if err != nil {
			t.Fatal(err)
		}
		r := originFixture()
		mkdirOrigin(t, sim, r.Stream)
		raw := encodeFor(t, r, 1, r.Payload)
		f, err := sim.Open(t.Context(), OriginDirectory(r.Stream)+"/"+FrameName(1), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(t.Context(), raw, 0); err != nil {
			t.Fatal(err)
		}
		if synced {
			if err := SyncDirectory(t.Context(), sim, OriginDirectory(r.Stream)); err != nil {
				t.Fatal(err)
			}
		}
		sim.Crash()
		s, end, err := LookAtOriginSource(t.Context(), sim, r.Stream, OriginLimits{})
		if err != nil || end != nil || (s.Next() == 2) != synced {
			t.Fatalf("synced %v: next %v, %v %v", synced, s, end, err)
		}
	}
}
