package normalnode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// What B kept in memory goes into its own journal before its report for a takeover
// (docs/spec/Transactions/16-the-takeover-of-a-daemon.md, item 3; r15 slice 7a). survey.Kept reads it.

// keptSet is the seal of B on its way there. It is taken once, so each attempt goes on with the same one.
type keptSet struct {
	mu     sync.Mutex
	taken  bool
	next   record.PartnerKept // the next record to write, without its frame
	frames [][]byte           // of the places from next on
}

// errKeptEnd: only a new start can tell how far the set came, and that start has lost the memory.
var errKeptEnd = errors.New("normalnode: what this node kept in memory of the sequencer's work is not whole in its journal")

// forReport ends B's roles under the authority with hash for good. ok is false if this launch has none, or lost what they
// kept: then there is no set.
func (k *KeptPartners) forReport(ctx context.Context, hash record.Hash) (s *keptSet, ok bool, err error) {
	p := k.of(hash)
	if p == nil {
		return nil, false, nil
	}
	if err := ctxlock.Lock(ctx, &p.set.mu); err != nil {
		return nil, false, err
	}
	defer p.set.mu.Unlock()
	if p.set.taken {
		return &p.set, true, nil
	}
	frames, err := k.sealWithin(ctx, hash)
	if errors.Is(err, origintxn.ErrLost) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &p.set, true, p.set.take(hash, frames)
}

// never is the set of a launch that B's authority names and that had no roles under the one with hash: it accepted nothing, and only
// a whole set says so. The roles cannot begin any more behind it.
func (k *KeptPartners) never(hash record.Hash) (*keptSet, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.kept[hash] != nil {
		return nil, fmt.Errorf("normalnode: this launch has roles for this authority: %w", origintxn.ErrRole)
	}
	if s := k.none[hash]; s != nil {
		return s, nil
	}
	s := new(keptSet)
	if err := s.take(hash, nil); err != nil {
		return nil, err
	}
	if k.none == nil {
		k.none = map[record.Hash]*keptSet{}
	}
	k.none[hash] = s
	return s, nil
}

// TakeoverKept is what S4 rests on under an authority with transactions: the word about the set that B wrote, from the disk of this
// node, which has the journals of both since S2. Each node reads it again at S5. The controller asks it of its own node, through the
// door as every ask.
func (n *Node) TakeoverKept(ctx context.Context, s takeover.Survey) (survey.KeptWord, error) {
	id := n.lifetime.Identity()
	return throughDoor(ctx, n, record.Launch{Node: id.Node, Incarnation: id.Incarnation}, s.Promise, record.ReportSurvey,
		func(ctx context.Context, r *nodeReport) (survey.KeptWord, error) { return r.keptWord(ctx) })
}

// keptWord remembers the word for the attempt: the look can take longer than one ask, and the next one gets what it left. Behind S2
// no record of a set comes any more.
func (r *nodeReport) keptWord(ctx context.Context) (none survey.KeptWord, err error) {
	if k := r.memory().kept; k != nil && k.attempt == r.promise.Transition {
		return k.word, nil
	}
	d, _, err := r.standing(ctx)
	if err != nil {
		return none, err
	}
	word, err := survey.KeptWordOf(r.authority, d.disk.Journals)
	if err == nil {
		r.memory().kept = &keptOf{r.promise.Transition, word}
	}
	return word, err
}

type keptOf struct {
	attempt record.UUID
	word    survey.KeptWord
}

// take puts the frames in the order of their digests: the roles give them in none.
func (s *keptSet) take(hash record.Hash, frames [][]byte) error {
	if uint64(len(frames)) >= math.MaxUint32 {
		return fmt.Errorf("%w: %d frames in memory", survey.ErrTooLarge, len(frames))
	}
	sums := make(map[*byte]record.Hash, len(frames))
	for _, raw := range frames {
		if len(raw) == 0 || len(raw) > record.MaxKeptFrame {
			return fmt.Errorf("%w: a frame of %d bytes in memory", survey.ErrTooLarge, len(raw))
		}
		sums[&raw[0]] = sha256.Sum256(raw)
	}
	frames = slices.Clone(frames)
	slices.SortFunc(frames, func(x, y []byte) int { a, b := sums[&x[0]], sums[&y[0]]; return bytes.Compare(a[:], b[:]) })
	s.frames = slices.CompactFunc(frames, bytes.Equal)
	s.next = record.PartnerKept{Authority: hash, Set: record.PartnerSet(hash, s.frames), Of: uint32(len(s.frames)), Place: 1}
	s.taken = true
	return nil
}

// work is what the records of the set count for in a report (record.WorkOf).
func (s *keptSet) work() int64 {
	fixed := record.WorkOf(nil) + record.MaxFrame - record.MaxKeptFrame
	sum := fixed // the closing one
	for _, raw := range s.frames {
		sum += fixed + int64(len(raw))
	}
	return sum
}

// write hands on what is not written yet, in its order, and lets go of each frame that is. The caller has mu.
func (s *keptSet) write(put func(record.PartnerKept) error) error {
	for s.next.Place <= s.next.Of+1 {
		p := s.next
		if !p.Closes() {
			p.Frame = s.frames[0]
		}
		if err := put(p); err != nil {
			return fmt.Errorf("%w: %d of %d frames: %w", errKeptEnd, s.next.Place-1, s.next.Of, err)
		}
		if !p.Closes() {
			s.frames = s.frames[1:]
		}
		s.next.Place++
	}
	return nil
}

// keepsOf takes what this launch kept as the partner. No report is made before all of it is in the journal (endWork). The report
// says that the memory is lost if there ever was anything in it (partnerLedger.Preserve), though what is left is in the journal: S4 takes the other word as one that B accepted
// no step of A's own work (survey.LostSequencer), and only who reads the set can know better.
func (r *nodeReport) keepsOf(ctx context.Context, partners *KeptPartners, hash record.Hash) error {
	set, ok, err := partners.forReport(ctx, hash)
	if ok {
		r.kept, r.lostRAM = set, r.lostRAM || set.next.Of > 0
	}
	return err
}

// keep makes the set durable in the journal of this launch, before that takes no more work. A repeat goes on where the last call
// ended: an append of which nobody knows how it ended closes the journal until a restart. A set that this disk has no room for in a
// report is not begun: it would stay there, and no later launch could make a report either.
func (r *nodeReport) keep(ctx context.Context) error {
	if r.kept == nil {
		return nil
	}
	if err := ctxlock.Lock(ctx, &r.kept.mu); err != nil {
		return err
	}
	defer r.kept.mu.Unlock()
	if r.kept.next.Place == 1 {
		d, err := r.read(ctx)
		if err != nil {
			return err
		}
		if work := r.kept.work(); work > d.left {
			return fmt.Errorf("%w: this node kept %d bytes in memory, and beside the work on its disk a report has room for %d", survey.ErrTooLarge, work, d.left)
		}
	}
	j, err := r.journals.Journal(ctx, r.own())
	if err != nil {
		return err
	}
	return j.exclusiveWithin(ctx, func() error {
		return r.kept.write(func(p record.PartnerKept) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			now := r.now()
			raw, err := record.EncodeNormal(record.NormalRecord{Stream: r.own(), Sequence: j.Next(), Operation: authorityID(p.Authority, "what the partner kept"), Creator: r.self,
				Observed: record.Time{Seconds: now.Unix(), Nanoseconds: uint32(now.Nanosecond())}, Payload: p})
			if err == nil {
				_, err = j.Append(context.WithoutCancel(ctx), raw) // an append that ends half way costs the memory, see flush
			}
			return err
		})
	})
}
