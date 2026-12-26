package book

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// Link is A's side of one install: its origin stream and its session with B.
type Link interface {
	// Ask sends ask, whose Nonce it sets, to B and returns the answer.
	Ask(ctx context.Context, ask record.SnapshotAsk) (record.SnapshotAnswer, error)
	// Place writes payload durably at the next position of A's stream and
	// returns the frame. It must not wait for a session. With an error it
	// returns the frame too if it may have been written.
	Place(ctx context.Context, set record.UUID, payload any) ([]byte, error)
}

// Records is what one barrier service of A works on (barrier.Records).
type Records struct {
	book    *Book
	link    Link
	entries []barrier.Entry
	auth    record.NormalAuthority
	epoch   uint64
	hash    record.Hash
	sent    map[[32]byte]bool // B holds it
	broken  error             // a write that failed or was refused
}

var _ barrier.Records = (*Records)(nil)

// Join exchanges the records with B and returns A's records for one install of
// authority, whose sequencer this node is.
// Afterwards A and B hold the same items: everything either had. Until B
// answers there are no records, so no service and no admission. A B whose book lost
// records first gets A's; if it still lacks some then, there are none either.
func (b *Book) Join(ctx context.Context, link Link, authority record.NormalAuthority) (*Records, error) {
	r := &Records{book: b, link: link, auth: authority, sent: map[[32]byte]bool{}}
	var err error
	if r.epoch, err = b.epochOf(authority); err != nil {
		return nil, err
	}
	if r.hash, err = record.NormalAuthorityHash(authority); err != nil {
		return nil, err
	}
	b.mu.Lock()
	err = b.readLocked(r.epoch)
	b.mu.Unlock()
	if err != nil {
		return nil, err
	}
	err = r.fetch(ctx)
	if errors.Is(err, errPartnerLost) {
		if err := b.notePartnerLoss(ctx); err != nil {
			return nil, err
		}
		// B takes our items all the same. Whether they made it whole, only it can say.
		if err = r.heal(ctx); err == nil {
			err = r.fetch(ctx)
		}
	}
	if err != nil {
		return nil, err
	}
	// B is there, so this pair may decide from here on.
	if err := b.put(ctx, pair{r.epoch, authority.Sequencer, authority.OwnerPartner}.item(), 0); err != nil {
		return nil, fmt.Errorf("snapshot book: %w", err)
	}
	if r.entries, err = b.Entries(ctx); err != nil {
		return nil, err
	}
	return r, r.send(ctx, true)
}

// errPartnerLost: B's book lacks records of B's own streams (record.SnapshotLost).
var errPartnerLost = fmt.Errorf("%w: the book of the owner partner lacks some that its journals let go, and this node could not give it all of them", ErrMissing)

// fetch takes every item of B.
func (r *Records) fetch(ctx context.Context) error {
	b := r.book
	for n := uint64(0); ; n++ {
		a, err := r.link.Ask(ctx, record.SnapshotAsk{Op: record.SnapshotFetch, Index: n})
		if err != nil {
			return err
		}
		if a.State == record.SnapshotEnd {
			if err := b.put(ctx, item{kind: itemCount}, a.Count); err != nil {
				return err
			}
			return nil
		}
		if a.State == record.SnapshotLost {
			return errPartnerLost
		}
		if a.State != record.SnapshotOK || a.Item == 0 {
			return fmt.Errorf("snapshot book: B returned no item %d", n)
		}
		i := item{a.Item, bytes.Clone(a.Body)}
		if err := b.put(ctx, i, 0); err != nil {
			return fmt.Errorf("snapshot book: item %d of B: %w", n, err)
		}
		r.sent[i.key()] = true
	}
}

// heal sends B every item that this node has, whether or not B says OK: its book lost
// some. It proves nothing (r.sent stays), so everything is fetched and compared after it.
func (r *Records) heal(ctx context.Context) error {
	items, count, err := r.book.list(ctx)
	if err != nil {
		return err
	}
	for _, i := range items {
		a, err := r.link.Ask(ctx, record.SnapshotAsk{Op: record.SnapshotStore, Index: count, Item: i.kind, Body: i.body})
		if err != nil {
			return err
		}
		if a.State != record.SnapshotOK && a.State != record.SnapshotLost {
			return errors.New("snapshot book: B, which lost records, did not take one of this node")
		}
	}
	return nil
}

// Entries implements barrier.Records.
func (r *Records) Entries() []barrier.Entry { return r.entries }

// Append implements barrier.Records: the record exists once A's stream has it.
// B's copy follows with the next Settle.
func (r *Records) Append(ctx context.Context, creator record.Launch, kind uint16, body []byte) (record.NormalRef, error) {
	if r.broken != nil {
		return record.NormalRef{}, r.broken
	}
	payload, err := record.DecodeSnapshotPayload(kind, body)
	if err != nil {
		return record.NormalRef{}, err
	}
	if creator != r.book.self {
		return record.NormalRef{}, errors.New("snapshot book: creator is not this launch")
	}
	frame, err := r.book.place(ctx, func() ([]byte, error) { return r.link.Place(ctx, setOf(payload), payload) })
	if b, ok := payload.(record.SnapshotBarrier); ok && b.Phase == record.SnapshotRequested && errors.Is(err, segment.ErrNoRoom) {
		return record.NormalRef{}, fmt.Errorf("snapshot book: %w: %w", barrier.ErrNoSetRoom, err)
	}
	if err != nil {
		// The record may be in the stream all the same. Nothing may follow
		// it, a decision least of all: it could contradict it. A refused one
		// is surely not there, but the barrier cannot go on without it.
		state := barrier.ErrUncertain
		if errors.Is(err, segment.ErrNoRoom) {
			state = barrier.ErrRefused
		}
		r.broken = fmt.Errorf("snapshot book: %w: %w", state, err)
		return record.NormalRef{}, r.broken
	}
	ref, err := record.NormalReference(frame)
	if err != nil {
		return record.NormalRef{}, err
	}
	r.entries = append(r.entries, barrier.Entry{Ref: ref, Kind: kind, Body: bytes.Clone(body)})
	return ref, nil
}

func setOf(payload any) record.UUID {
	switch p := payload.(type) {
	case record.SnapshotBarrier:
		return p.Set
	case record.SnapshotHoldAck:
		return p.Set
	case record.BackupRelease:
		return p.Set
	}
	return record.UUID{}
}

// Settle implements barrier.Records: it sends B, in order, what B does not
// hold yet.
func (r *Records) Settle(ctx context.Context) error {
	if r.broken != nil {
		return r.broken
	}
	return r.send(ctx, false)
}

// send tells B with every record how many exist. Within Join that is all of
// them, because a new B with only a part of them must not serve without A.
// Later B has everything that had an effect, and the records of a batch have
// none before the whole batch is sent. So B counts only what it gets and can
// serve if A dies within the batch.
func (r *Records) send(ctx context.Context, joining bool) error {
	items, count, err := r.book.list(ctx)
	if err != nil {
		return err
	}
	for _, i := range items {
		k := i.key()
		if r.sent[k] {
			continue
		}
		if !joining {
			count = uint64(len(r.sent)) + 1
		}
		a, err := r.link.Ask(ctx, record.SnapshotAsk{Op: record.SnapshotStore, Index: count, Item: i.kind, Body: i.body})
		if err != nil {
			return err
		}
		if a.State != record.SnapshotOK {
			return errors.New("snapshot book: B did not store a record")
		}
		r.sent[k] = true
	}
	return nil
}

// Decide implements barrier.Records. B comes first: in one epoch it records
// one end of a set. A holds the decision too before it writes the end, so that
// each node of the pair, with any partner, brings it to the next sequencer.
func (r *Records) Decide(ctx context.Context, end []byte) error {
	if r.broken != nil {
		return r.broken
	}
	v, err := record.DecodeSnapshotPayload(record.NormalSnapshotBarrierKind, end)
	if err != nil {
		return err
	}
	b, _ := v.(record.SnapshotBarrier) // the kind fixes the type
	body, err := record.EncodeSnapshotDecision(record.SnapshotDecision{Epoch: r.epoch, Authority: r.hash, End: b})
	if err != nil {
		return err
	}
	return r.decide(ctx, record.SnapshotDecide, item{record.SnapshotItemDecision, body})
}

// DecideRelease implements barrier.Records, in the order of Decide.
func (r *Records) DecideRelease(ctx context.Context, release []byte) error {
	if r.broken != nil {
		return r.broken
	}
	v, err := record.DecodeSnapshotPayload(record.NormalBackupReleaseKind, release)
	if err != nil {
		return err
	}
	b, _ := v.(record.BackupRelease) // the kind fixes the type
	body, err := record.EncodeSnapshotReleaseDecision(record.SnapshotReleaseDecision{Epoch: r.epoch, Authority: r.hash, Release: b})
	if err != nil {
		return err
	}
	return r.decide(ctx, record.SnapshotDecideRelease, item{record.SnapshotItemReleaseDecision, body})
}

func (r *Records) decide(ctx context.Context, op uint8, i item) error {
	a, err := r.link.Ask(ctx, record.SnapshotAsk{Op: op, Body: i.body})
	if err != nil {
		return err
	}
	if a.State != record.SnapshotOK {
		return errors.New("snapshot book: B did not record the decision")
	}
	r.sent[i.key()] = true
	r.book.mu.Lock()
	defer r.book.mu.Unlock()
	return r.book.decideLocked(context.WithoutCancel(ctx), i, func() (record.NormalAuthority, error) { return r.auth, nil })
}

// Decided implements barrier.Records.
func (r *Records) Decided(set record.UUID) []byte { return r.last(place{set, placeEnd}) }

// DecidedRelease implements barrier.Records.
func (r *Records) DecidedRelease(set record.UUID, retire bool) []byte {
	if retire {
		return r.last(place{set, placeRetire})
	}
	return r.last(place{set, placeRelease})
}

func (r *Records) last(at place) []byte {
	r.book.mu.Lock()
	defer r.book.mu.Unlock()
	return r.book.last[at].payload
}
