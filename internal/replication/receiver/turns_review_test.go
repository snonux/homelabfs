package receiver

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

// Review of task hb5, H1 and F1.

var errCut = errors.New("the pass is cut")

// openTrimmed is open with the reserve of a trimmed stream.
func (l *lab) openTrimmed() {
	l.t.Helper()
	l.open()
	if err := l.own.ReserveRelease(context.Background(), []record.UUID{}); err != nil {
		l.t.Fatal(err)
	}
}

// confirmed checks every checkpoint in the own stream against what the copies were
// given, and returns the position of the latest one of each stream.
func (l *lab) confirmed(what string, given []*foreign) map[record.OriginStream]uint64 {
	l.t.Helper()
	at, through := map[record.OriginStream]uint64{}, map[record.OriginStream]uint64{}
	for _, r := range l.ownFrames() {
		c, ok := r.Payload.(record.NormalFrontier)
		if !ok {
			continue
		}
		i := slices.IndexFunc(given, func(f *foreign) bool { return f.stream == c.Stream })
		switch {
		case i < 0 || c.Durable > uint64(len(given[i].frames)):
			l.t.Fatalf("%s: checkpoint %d confirms %d, which was never given", what, r.Sequence, c.Durable)
		case c.Durable > 0 && c.Sources[0].Last != given[i].ref(int(c.Durable)):
			l.t.Fatalf("%s: checkpoint %d names another frame %d", what, r.Sequence, c.Durable)
		case c.Durable < through[c.Stream]:
			l.t.Fatalf("%s: checkpoint %d goes back from %d to %d", what, r.Sequence, through[c.Stream], c.Durable)
		}
		at[c.Stream], through[c.Stream] = r.Sequence, c.Durable
	}
	return at
}

// Between two turns of a pass come frames of copies that were done and of others, own
// writes that begin new instances, trims of the own stream, and power cuts. No
// checkpoint says more than its copy has, none goes back, none is counted wrongly, and
// in the end every copy is confirmed.
func TestReviewTurnsBesideEverything(t *testing.T) {
	var turns, trims, cuts atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(24) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				turnsBeside(t, seed, &turns, &trims, &cuts)
			})
		}
	})
	if turns.Load() < 300 || trims.Load() < 20 || cuts.Load() < 20 {
		t.Fatalf("%d turns, %d trims, %d power cuts: this shows little", turns.Load(), trims.Load(), cuts.Load())
	}
	t.Logf("%d turns, %d trims, %d power cuts", turns.Load(), trims.Load(), cuts.Load())
}

func turnsBeside(t *testing.T, seed uint64, turns, trims, cuts *atomic.Int64) {
	r := rand.New(rand.NewPCG(seed, 21))
	l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: 40 + r.IntN(25), Bytes: 1 << 20}, Instances: 64})
	l.loan = seed%2 == 0
	l.openTrimmed()
	given := make([]*foreign, 2*turnWork+r.IntN(2*turnWork))
	for i := range given {
		given[i] = newForeign(t, origins[i%3])
		given[i].stream.Journal = record.UUID{0: 1, 15: byte(i + 1)}
		l.ingest(given[i].next())
	}
	lease := byte(0)
	between := func() {
		for range r.IntN(12) {
			if r.IntN(3) == 0 {
				l.ownWrite()
				continue
			}
			l.ingest(given[r.IntN(len(given))].next())
		}
		at := l.confirmed(fmt.Sprintf("seed %d, turn %d", seed, turns.Load()), given)
		// As the pins have it: what goes holds no latest checkpoint.
		in := l.own.Instances()
		if len(in) > 1 && in[0].Sealed && lease < 250 && !slices.ContainsFunc(given, func(f *foreign) bool { return at[f.stream] <= in[0].Last }) {
			lease++
			l.trimAgain(in[0].Last, lease)
			trims.Add(1)
		}
	}
	for range 36 {
		cut := r.IntN(12) // often behind the last turn
		err := l.rcv.FlushIn(t.Context(), func(turn func() error) error {
			if cut--; cut < 0 {
				return errCut
			}
			turns.Add(1)
			if err := turn(); err != nil {
				return err
			}
			between()
			return nil
		})
		if err != nil && !errors.Is(err, errCut) {
			t.Fatal(err)
		}
		disk := l.onDisk()
		for i, u := range disk {
			if used := l.rcv.used[u.in.Index]; err == nil && i < len(disk)-1 && (int64(used.frames) != u.frames || int64(used.bytes) != u.bytes) {
				t.Fatalf("seed %d: instance %d counted %+v, on disk %+v", seed, u.in.Index, used, u)
			}
		}
		if err != nil {
			cuts.Add(1)
			before := l.confirmed("before the cut", given)
			l.sim.Crash()
			l.openTrimmed()
			if after := l.confirmed("after the cut", given); !reflect.DeepEqual(before, after) {
				t.Fatalf("seed %d: checkpoints %v, after a power cut %v", seed, before, after)
			}
			for _, f := range given {
				if st := l.rcv.Status(f.stream); st.State != StateOK || st.Through != uint64(len(f.frames)) {
					t.Fatalf("seed %d: a copy after a power cut: %+v of %d", seed, st, len(f.frames))
				}
			}
		}
	}
	for range 40 { // a new instance brings a fresh budget
		l.flush()
		for range 16 {
			l.ownWrite()
		}
	}
	for _, f := range given {
		if st := l.rcv.Status(f.stream); st.CheckpointThrough != uint64(len(f.frames)) && !l.own.Reserve().Full {
			t.Fatalf("seed %d: a copy is never confirmed: %+v of %d", seed, st, len(f.frames))
		}
	}
}

// confirmingPeer is a replica that has durable what it was sent up to durable, and says
// so, but sometimes names another frame there.
type confirmingPeer struct {
	r       *rand.Rand
	l       *lab
	self    record.Launch
	refs    map[uint64]record.NormalRef
	through uint64 // without a gap
	seq     uint64 // of its own stream
	lied    bool   // its last checkpoint names another frame
	last    []byte
}

func (p *confirmingPeer) Close() error { return nil }

func (p *confirmingPeer) Need(context.Context, record.OriginStream) (delivery.Progress, error) {
	if p.r.IntN(12) == 0 {
		return delivery.Progress{}, errors.New("the peer is gone")
	}
	return p.progress(), nil
}

func (p *confirmingPeer) Deliver(_ context.Context, frame []byte) (delivery.Progress, error) {
	ref, err := record.NormalReference(frame)
	if err != nil {
		return delivery.Progress{}, err
	}
	p.refs[ref.Sequence] = ref
	if ref.Sequence == p.through+1 {
		p.through++
	}
	return p.progress(), nil
}

func (p *confirmingPeer) progress() delivery.Progress {
	if p.through == 0 || p.last != nil && p.r.IntN(3) == 0 {
		return delivery.Progress{Checkpoint: p.last, Received: p.through}
	}
	last := p.refs[p.through]
	if p.lied = p.r.IntN(10) == 0; p.lied {
		last.SHA256[3] ^= 1
	}
	p.seq++
	b, err := record.EncodeNormal(record.NormalRecord{Stream: streamOf(p.self.Node), Sequence: p.seq, Operation: id(90), Creator: p.self,
		Payload: record.NormalFrontier{Stream: ownStream(), Received: p.through, Durable: p.through,
			Sources: []record.SourceCoverage{{Stream: ownStream(), Holder: p.self, Through: p.through, Last: last}}}})
	if err != nil {
		p.l.t.Fatal(err)
	}
	p.last = b
	return delivery.Progress{Checkpoint: b, Received: p.through}
}

// The real sender over a real stream with own writes, checkpoints, rollovers, trims and
// restarts, against peers that confirm rightly and wrongly. What each pass says is what
// the frames on disk, read one by one, give. A replica is CURRENT only with every owed
// frame.
func TestReviewSenderAgainstTheDisk(t *testing.T) {
	var current, behind, conflict, trims atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(30) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				senderAgainstTheDisk(t, seed, &trims, func(s delivery.State) {
					switch s {
					case delivery.StateCurrent:
						current.Add(1)
					case delivery.StateBehind:
						behind.Add(1)
					case delivery.StateConflict:
						conflict.Add(1)
					}
				})
			})
		}
	})
	t.Logf("%d current, %d behind, %d conflict, %d trims", current.Load(), behind.Load(), conflict.Load(), trims.Load())
	if current.Load() < 300 || behind.Load() < 300 || conflict.Load() < 50 || trims.Load() < 30 {
		t.Fatal("this shows little")
	}
}

func senderAgainstTheDisk(t *testing.T, seed uint64, trims *atomic.Int64, saw func(delivery.State)) {
	ctx, r := t.Context(), rand.New(rand.NewPCG(seed, 22))
	l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: 12 + r.IntN(20), Bytes: 1 << 20}, Instances: 40})
	l.loan = true
	l.open()
	f, lease := newForeign(t, origins[0]), byte(0)
	peers := map[record.UUID]*confirmingPeer{}
	var replicas []record.Launch
	for _, n := range []record.UUID{id(23), id(30)} {
		peers[n] = &confirmingPeer{r: r, l: l, self: launchOf(n), refs: map[uint64]record.NormalRef{}}
		replicas = append(replicas, launchOf(n))
	}
	credits, err := admission.New(admission.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	begin := func() *delivery.Sender {
		s, err := delivery.NewSender(delivery.SenderConfig{Self: l.self, Volume: id(2), Held: []delivery.Held{{Stream: ownStream(), Source: l.own}}, Credits: credits, Replicas: replicas, Batch: 1 + r.IntN(9),
			Dial: func(_ context.Context, to record.Launch) (delivery.Peer, error) { return peers[to.Node], nil }})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := begin()
	for step := range 90 {
		switch k := r.IntN(20); {
		case k < 8:
			for range 1 + r.IntN(6) {
				l.confirm(f)
			}
		case k < 13 && l.own.Next() > 1:
			for range 1 + r.IntN(4) {
				l.ownWrite()
			}
		case k == 13:
			l.sim.Crash()
			l.open()
			s = begin()
		case k == 14:
			in := l.own.Instances()
			if len(in) < 3 || peers[id(23)].through < in[0].Last || peers[id(30)].through < in[0].Last {
				break
			}
			if err := s.Maintain(ctx, ownStream(), func(delivery.Input, *segment.OriginSource) (bool, error) {
				lease++
				l.trimAgain(in[0].Last, lease)
				return true, nil
			}); err != nil {
				t.Fatal(err)
			}
			trims.Add(1)
		}
		rep, err := s.Pass(ctx)
		if err != nil {
			t.Fatalf("seed %d, step %d: %v", seed, step, err)
		}
		var owed uint64
		if err := s.Maintain(ctx, ownStream(), func(in delivery.Input, _ *segment.OriginSource) (bool, error) {
			var disk []delivery.Frame
			for _, rec := range l.ownFrames() {
				b, err := record.EncodeNormal(rec)
				if err != nil {
					return false, err
				}
				ref, err := record.NormalReference(b)
				if err != nil {
					return false, err
				}
				disk = append(disk, delivery.Frame{Ref: ref, Bytes: int64(len(b))})
				if ref.Kind != record.NormalFrontierKind {
					owed = ref.Sequence
				}
			}
			if len(in.Runs) != 0 || !slices.Equal(disk, slices.DeleteFunc(slices.Clone(in.Frames), func(f delivery.Frame) bool { return f.Ref.Stream != ownStream() })) {
				t.Fatalf("seed %d, step %d: the evidence is not what is on disk", seed, step)
			}
			d := delivery.Derive(in)
			want := slices.DeleteFunc(d.Lag, func(g delivery.Lag) bool { return g.Stream != ownStream() })
			obligations := slices.DeleteFunc(d.Obligations, func(o delivery.Obligation) bool { return o.Stream != ownStream() })
			if !reflect.DeepEqual(want, rep.Lag) || !slices.Equal(obligations, rep.Obligations) {
				t.Fatalf("seed %d, step %d: the pass says\n%+v\nthe disk\n%+v", seed, step, rep.Lag, want)
			}
			return false, nil
		}); err != nil {
			t.Fatal(err)
		}
		for _, g := range rep.Lag {
			saw(g.State)
			if p := peers[g.Replica.Node]; g.State == delivery.StateCurrent && p.through < owed {
				t.Fatalf("seed %d, step %d: CURRENT with %d of %d", seed, step, p.through, owed)
			}
		}
	}
}
