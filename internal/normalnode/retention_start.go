package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/retention"
)

// The trim below a start (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 17). A chain with
// transactions has no published checkpoint and no archive. What lets its frames go is the last start of which this
// node noted that all nodes keep it: a recovery begins there or later, and reads no frame below the one at the cut.
// All else that keeps a frame is as for every trim: the other nodes' receiver checkpoints, this node's own
// evidence, B's pin, and what the caller surveys.
//
// Each node trims by its own store, so nobody has to ask for a lease. No daemon sets a startLeaser.

var (
	errTrimNoStart = fmt.Errorf("WAITING(start): this node knows of no start of the installed authority on which all nodes agree: %w", fsapi.Unavailable)
	errNoArchive   = errors.New("normalnode: a start has no archive")
)

// agreedStarts is what a trim asks of a store of starts.
type agreedStarts interface {
	keptStarts
	Named(digest record.Hash) (keepstore.KeptStart, bool)
}

// startLeaser is a RetentionLeaser over this node's own store of starts. survey gives the pins of the categories that a
// start says nothing of, and which of them it looked at: one that is not among them blocks every trim.
type startLeaser struct {
	starts agreedStarts
	survey func(ctx context.Context, volume record.UUID) ([]retention.Pin, []retention.Category, error)
	holds  retention.RecoveryHolds
}

// Acquire implements RetentionLeaser. The pass holds the installed authority.
func (l *startLeaser) Acquire(ctx context.Context, volume record.UUID) (RetentionLease, error) {
	at, ok := l.starts.Agreed()
	if !ok {
		return nil, errTrimNoStart
	}
	id, err := newLeaseID()
	if err != nil {
		return nil, err
	}
	// At a start no transaction is open, and each answer that a client may ask for again is in it.
	ev := RetentionEvidence{Lease: id, Holds: l.holds, start: &trimStart{store: l.starts, at: at},
		Surveyed: []retention.Category{retention.CategoryCheckpoint, retention.CategoryHome, retention.CategoryTransaction, retention.CategoryResult}}
	if l.survey != nil {
		pins, surveyed, err := l.survey(ctx, volume)
		if err != nil {
			return nil, err
		}
		ev.Pins, ev.Surveyed = pins, append(ev.Surveyed, surveyed...)
	}
	return startLease{ev}, nil
}

type startLease struct{ ev RetentionEvidence }

func (l startLease) Evidence() RetentionEvidence { return l.ev }

func (startLease) VerifyArchive(context.Context, record.OriginStream, uint64, uint64) error {
	return errNoArchive // gcTrim.proven asks the store
}

func (startLease) Release(context.Context) error { return nil }

// trimStart is the start that a pass trims below.
type trimStart struct {
	store agreedStarts
	at    keepstore.KeptStart
}

// begins takes the start of the evidence for the checkpoint of the pass. Only its cuts are taken, which each node
// proved for itself: no recovery proves the rest of a start's manifest.
func (t *gcTrim) begins(s *trimStart) error {
	if s.at.Authority != t.hash {
		return errTrimNoStart
	}
	t.takes(s.at)
	return nil
}

func (t *gcTrim) takes(at keepstore.KeptStart) {
	t.start, t.ev.Checkpoint, t.m = &trimStart{store: t.ev.start.store, at: at}, at.Digest, record.ClosureCheckpoint{Sources: at.Sources()}
}

// goesOn lets the pass finish what an earlier one began under an earlier start. A release takes two passes under one
// checkpoint, and an A with much work makes a new start in between: then no release would ever be carried out.
// The release is this node's own frame, so the start was agreed when it was written, and it frees less than a later one.
// in has the frames of this node's own stream.
func (t *gcTrim) goesOn(ctx context.Context, in delivery.Input, src *segment.OriginSource) error {
	if t.start == nil {
		return nil
	}
	releases := refsOf(in.Frames, t.g.o.Stream, record.NormalSourceReleaseKind, record.NormalSourceReleaseKind)
	for _, ref := range slices.Backward(releases) {
		raw, err := t.g.src.Read(ctx, ref)
		if err != nil {
			return fmt.Errorf("retention: own release %d: %w", ref.Sequence, err)
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return fmt.Errorf("retention: own release %d: %w", ref.Sequence, err)
		}
		p, ok := r.Payload.(record.SourceRelease)
		if !ok || p.Stream != t.stream() {
			continue
		}
		_, low := inventoryOf(p.Stream, src)
		at, kept := t.start.store.Named(p.Checkpoint)
		if last, now := at.At(p.Stream), t.start.at.At(p.Stream); kept && (low <= p.Through || src.Remnant()) && at.Authority == t.hash && last != nil && now != nil && last.Sequence <= now.Sequence {
			t.takes(at)
		}
		return nil
	}
	return nil
}

// proven is the last look before frames go for good: this node can still read the whole start, with its images.
func (t *gcTrim) proven(ctx context.Context, stream record.OriginStream, from, through uint64) error {
	if t.start == nil {
		if err := t.lease.VerifyArchive(ctx, stream, from, through); err != nil {
			return fmt.Errorf("retention archive: %w", err)
		}
		return nil
	}
	start, _, ok, err := t.start.store.LoadDigest(ctx, t.start.at.Digest)
	if err != nil || !ok {
		return errors.Join(fmt.Errorf("retention: the start %x that lets frames go cannot be read here", t.start.at.Digest[:4]), err)
	}
	if last := start.At(stream); last == nil || through >= last.Sequence {
		return fmt.Errorf("retention: a trim through frame %d of journal %s, and the start needs the one at its cut", through, stream.Journal)
	}
	return nil
}

// withStart adds the cuts of the last agreed start under a to what the closure's checkpoint covers: B's pin ends there
// too. A recovery begins at that start or at a later one, so it asks for none of the released slots below it.
func (e pinEnds) withStart(a record.NormalAuthority, starts *startsConfig) (pinEnds, error) {
	if starts == nil {
		return e, nil
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return nil, err
	}
	at, ok := starts.store.Agreed()
	if !ok || at.Authority != hash {
		return e, nil
	}
	out := slices.Clone(e)
	for _, c := range at.Sources() {
		if i := slices.IndexFunc(out, func(x record.SourceCut) bool { return x.Stream == c.Stream }); i < 0 {
			out = append(out, c)
		} else if out[i].Through < c.Through {
			out[i] = c
		}
	}
	return out, nil
}
