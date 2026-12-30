package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// reviewOpusRestore runs the private restore with a checker built by mk
// from the installed checkpoint. It returns how many claims passed the
// checker and the restore error. A successful restore is discarded.
func reviewOpusRestore(t *testing.T, seed uint64, mk func(record.ClosureCheckpoint, func(record.ClosureCheckpoint) (logicalview.CheckPublication, error)) (logicalview.CheckPublication, error)) (int, error) {
	t.Helper()
	_, r, in := bootstrapFixture(t, seed)
	checked := 0
	in.CheckPublished = func(m record.ClosureCheckpoint, retired logicalview.RetiredClaims) (logicalview.CheckPublication, error) {
		check, err := mk(m, func(m record.ClosureCheckpoint) (logicalview.CheckPublication, error) {
			return fsservice.CheckReplicaPublications(m, retired, in.View.Authority, in.Frames)
		})
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, before storage.Image, c logicalview.Claim) error {
			if err := check(ctx, before, c); err != nil {
				return err
			}
			checked++
			return nil
		}, nil
	}
	s, _, err := r.RestoreInstalled(t.Context(), in)
	if s != nil {
		_ = s.Close()
	}
	return checked, err
}

// Each daemon lifetime writes a new journal and the closure checkpoint
// lists every view stream (Checkpoints-W3-daemon-wiring.md, "Earlier
// streams"; closure.sourceCuts). After any restart before the cut, the
// cut therefore names two journals for that node. 7783812a refused such
// a cut, so no cluster in which a node ever restarted could bootstrap.
// Since the journal is bound to the lifetime, only a cut that names two
// journals of one lifetime is refused.
func TestReviewOpusEarlierLifetimeJournalInCut(t *testing.T) {
	for _, name := range []string{"earlier lifetime", "same lifetime"} {
		t.Run(name, func(t *testing.T) {
			checked, err := reviewOpusRestore(t, 6601, func(m record.ClosureCheckpoint, build func(record.ClosureCheckpoint) (logicalview.CheckPublication, error)) (logicalview.CheckPublication, error) {
				earlier := m.Sources[0]
				last := *earlier.Last
				earlier.Stream.Journal[0] ^= 1
				if name == "earlier lifetime" {
					last.Creator.Incarnation[0] ^= 1
				}
				last.Stream, last.Sequence, last.Kind = earlier.Stream, 3, record.NormalResultKind
				earlier.Through, earlier.Last = 3, &last
				m.Sources = append(append([]record.SourceCut(nil), m.Sources...), earlier)
				return build(m)
			})
			if name == "earlier lifetime" && (checked != 2 || err != nil) {
				t.Fatal("a restart before the cut blocked the suffix", checked, err)
			}
			if name == "same lifetime" && (checked != 0 || !errors.Is(err, fsapi.Unsupported)) {
				t.Fatal("one lifetime has two journals in the cut", checked, err)
			}
		})
	}
}

// Positions are kept per stream, which includes the node. A journal UUID
// that also appears under another node in the cut must not block the
// real node's writes.
func TestReviewOpusSharedJournalUUIDOtherNode(t *testing.T) {
	checked, err := reviewOpusRestore(t, 6602, func(m record.ClosureCheckpoint, build func(record.ClosureCheckpoint) (logicalview.CheckPublication, error)) (logicalview.CheckPublication, error) {
		other := m.Sources[0]
		other.Stream.Origin[0] ^= 1 // a node absent from the authority
		other.Through = ^uint64(0) >> 1
		m.Sources = append(append([]record.SourceCut(nil), m.Sources...), other)
		return build(m)
	})
	if err != nil || checked != 2 {
		t.Fatal("a journal UUID listed under another node blocked the suffix", checked, err)
	}
}

// The checker advances its positions before the signature check and the
// redo. A claim that fails only at the redo (wrong predecessor image)
// leaves the positions advanced, so the same checker then refuses the
// genuine claim. That is fail closed; RestorePublished aborts on the first
// error and binds a new checker per checkpoint, so it never reuses one.
func TestReviewOpusCheckerAfterFailedRedo(t *testing.T) {
	var first, again error
	_, err := reviewOpusRestore(t, 6603, func(m record.ClosureCheckpoint, build func(record.ClosureCheckpoint) (logicalview.CheckPublication, error)) (logicalview.CheckPublication, error) {
		check, err := build(m)
		if err != nil {
			return nil, err
		}
		calls := 0
		return func(ctx context.Context, before storage.Image, c logicalview.Claim) error {
			calls++
			if calls > 1 {
				return check(ctx, before, c)
			}
			wrong := storage.CopyImage(before)
			wrong.Position.Sequence++
			first = check(ctx, wrong, c)
			again = check(ctx, before, c)
			return context.Canceled
		}, nil
	})
	if first == nil {
		t.Fatal("a wrong predecessor image passed the redo", first)
	}
	if again == nil || !errors.Is(again, fsapi.Stale) {
		t.Fatal("a reused checker accepted a claim after a failed check", again)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// Control: the genuine claim passes a fresh checker after a sibling
// checker failed on a wrong image, so the refusal above is only state.
func TestReviewOpusFreshCheckerAfterFailedRedo(t *testing.T) {
	var fresh error
	_, err := reviewOpusRestore(t, 6604, func(m record.ClosureCheckpoint, build func(record.ClosureCheckpoint) (logicalview.CheckPublication, error)) (logicalview.CheckPublication, error) {
		poisoned, err := build(m)
		if err != nil {
			return nil, err
		}
		clean, err := build(m)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, before storage.Image, c logicalview.Claim) error {
			wrong := storage.CopyImage(before)
			wrong.Position.Sequence++
			if poisoned(ctx, wrong, c) == nil {
				t.Error("a wrong predecessor image passed the redo")
			}
			fresh = clean(ctx, before, c)
			return context.Canceled
		}, nil
	})
	if fresh != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("a separate checker shared state", fresh, err)
	}
}
