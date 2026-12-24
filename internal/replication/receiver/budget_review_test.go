package receiver

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
)

// Review of task sc5: the budget rule against a second one that knows only the
// frames on disk.

// ownWrite appends one frame that is no checkpoint and reports whether there was
// room.
func (l *lab) ownWrite() bool {
	l.t.Helper()
	seq := l.own.Next()
	r := record.NormalRecord{Stream: ownStream(), Sequence: seq, Operation: id(80), Creator: l.self, Payload: record.OriginOpen{Segment: id(70), MaximumBytes: 1024}}
	if seq > 1 {
		r.Payload = record.OriginSeal{Segment: id(70), First: seq - 1, Last: seq - 1, Bytes: 1, SHA256: record.Hash{1}}
	}
	b, err := record.EncodeNormal(r)
	if err != nil {
		l.t.Fatal(err)
	}
	_, err = l.own.Append(context.Background(), b)
	if err != nil && !errors.Is(err, segment.ErrNoRoom) {
		l.t.Fatal(err)
	}
	return err == nil
}

// freshLease is trimLease with an ID of its own, so that one lab can trim often.
type freshLease struct {
	trimLease
	id byte
}

func (f freshLease) Acquire(ctx context.Context, n record.UUID) (retention.Lease, error) {
	if _, err := f.trimLease.Acquire(ctx, n); err != nil {
		return nil, err
	}
	return f, nil
}

func (f freshLease) Grant() retention.Grant {
	g := f.trimLease.Grant()
	g.Lease, g.Checkpoint = id(f.id), record.Hash{f.id}
	return g
}

func (l *lab) trimAgain(cover uint64, lease byte) {
	l.t.Helper()
	mkdirs(l.t, l.sim, "intents")
	res, err := retention.Trim(l.t.Context(), retention.TrimConfig{Self: l.self, Own: l.own, OwnStream: ownStream(), Target: l.own, TargetStream: ownStream(),
		Backend: l.sim, Intents: l.sim, IntentDir: "intents", Leases: freshLease{trimLease{cover}, lease},
		Discharge: retention.DischargeFunc(func(context.Context, record.NormalRef) ([]record.Launch, error) { return nil, nil })})
	if err != nil || res.Through != cover {
		l.t.Fatalf("trim: %+v %v", res, err)
	}
	if err := l.own.Reopen(l.t.Context()); err != nil {
		l.t.Fatal(err)
	}
}

type usedOnDisk struct {
	in          segment.OriginInstance
	frames, all int64
	bytes       int64
}

// onDisk reads what each instance holds from the frames alone.
func (l *lab) onDisk() []usedOnDisk {
	l.t.Helper()
	var out []usedOnDisk
	for _, in := range l.own.Instances() {
		out = append(out, usedOnDisk{in: in})
	}
	for _, r := range l.ownFrames() {
		b, err := record.EncodeNormal(r)
		if err != nil {
			l.t.Fatal(err)
		}
		for i := range out {
			if u := &out[i]; u.in.First <= r.Sequence && r.Sequence <= u.in.Last {
				u.all++
				if _, ok := r.Payload.(record.NormalFrontier); ok {
					u.frames++
					u.bytes += int64(len(b))
				}
			}
		}
	}
	return out
}

// allowed is the rule in other words: old is the one of before sc5, and with the
// loan all instances after the write may together be over by one 32nd.
func (l *lab) allowed(all []usedOnDisk, size int64) (old, loan bool) {
	frames, bytes := int64(l.limit.Instance.Segments), l.limit.Instance.Bytes
	all = slices.Clone(all)
	last := len(all) - 1
	if last < 0 || all[last].in.Sealed || all[last].all == frames || all[last].in.Bytes+size > bytes {
		all, last = append(all, usedOnDisk{}), last+1
	}
	all[last].frames++
	all[last].bytes += size
	x, y := max(1, frames/8), max(1, bytes/8)
	old = all[last].frames <= x && all[last].bytes <= y
	var overFrames, overBytes int64
	for _, u := range all {
		overFrames += max(0, u.frames-x)
		overBytes += max(0, u.bytes-y)
	}
	n := int64(l.limit.Instances)
	return old, old || overFrames <= n*frames/32 && overBytes <= n*bytes/32
}

// Random own writes, checkpoints, crashes and trims: the receiver decides at every
// step as the frames on disk say. Without the loan that is the rule of before.
// Instances end by frames in some seeds and by bytes in others.
func TestReviewBudgetSaysWhatTheDiskSays(t *testing.T) {
	var rolls, trims, borrowed, refused atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(40) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				followDisk(t, seed, &rolls, &trims, &borrowed, &refused)
			})
		}
	})
	if rolls.Load() < 100 || trims.Load() < 20 || borrowed.Load() < 100 || refused.Load() < 100 {
		t.Fatalf("%d rollovers, %d trims, %d borrowed, %d refused: this shows little", rolls.Load(), trims.Load(), borrowed.Load(), refused.Load())
	}
	t.Logf("%d rollovers, %d trims, %d borrowed, %d refused", rolls.Load(), trims.Load(), borrowed.Load(), refused.Load())
}

func followDisk(t *testing.T, seed uint64, rolls, trims, borrowed, refused *atomic.Int64) {
	r := rand.New(rand.NewPCG(seed, 11))
	limit := segment.OriginLimits{Instance: segment.Limits{Segments: 9 + r.IntN(24), Bytes: 64 << 10}, Instances: 24 + r.IntN(40)}
	if seed%4 > 1 {
		limit.Instance = segment.Limits{Segments: 4096, Bytes: int64(6000 + r.IntN(12000))}
	}
	l := newLab(t, limit)
	l.loan = seed%2 == 0
	l.open()
	f, lease := newForeign(t, origins[0]), byte(0)
	for step := range 160 {
		before := len(l.own.Instances())
		switch k := r.IntN(100); {
		case k < 60:
			l.confirm(f)
		case k < 85:
			if l.own.Next() > 1 {
				l.ownWrite()
			}
		case k < 92:
			l.sim.Crash()
			l.open()
		default:
			if ins := l.own.Instances(); len(ins) > 3 && ins[0].Sealed {
				lease++
				l.trimAgain(ins[0].Last, lease)
				trims.Add(1)
			}
		}
		if err := l.rcv.scanOwn(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(l.own.Instances()) > before {
			rolls.Add(1)
		}
		disk := l.onDisk()
		for _, size := range []int64{1, 300, 658, 2000} {
			old, loan := l.allowed(disk, size)
			want := old
			if l.loan {
				want = loan
			}
			if got := l.rcv.budgetAllows(size); got != want {
				t.Fatalf("seed %d, step %d, loan %v, %d bytes: %v, and the disk says %v: %+v", seed, step, l.loan, size, got, want, disk)
			}
			if want && !old {
				borrowed.Add(1)
			}
			if !want {
				refused.Add(1)
			}
		}
	}
}

// Without the reserve of a trimmed stream (the daemon today) the loan may take every
// place of the last instance. Before, 7/8 of it were left for a resolve or a denial.
// What then happens is an error by name; nothing is confirmed that is not there.
func TestReviewLoanTakesTheLastInstance(t *testing.T) {
	for _, loan := range []bool{false, true} {
		t.Run(fmt.Sprint("loan ", loan), func(t *testing.T) {
			const frames, instances = 16, 32
			l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: frames, Bytes: 64 << 10}, Instances: instances})
			l.loan = loan
			l.open()
			for l.own.Next() <= frames*(instances-1) {
				if !l.ownWrite() {
					t.Fatal("no room early")
				}
			}
			f := newForeign(t, origins[0])
			var err error
			for range 2 * frames {
				l.ingest(f.next())
				if err = l.rcv.Flush(t.Context()); err != nil {
					break
				}
			}
			left := frames*instances - int(l.own.Next()) + 1
			if want := map[bool]int{false: 14, true: 0}[loan]; left != want {
				t.Fatalf("%d places left for others, want %d", left, want)
			}
			if loan != errors.Is(err, segment.ErrNoRoom) || l.ownWrite() == loan {
				t.Fatalf("at the end: %v", err)
			}
			st := l.rcv.Status(f.stream)
			if st.CheckpointThrough != uint64(frames-left) {
				t.Fatalf("%+v", st)
			}
			l.sim.Crash()
			l.open()
			if again := l.rcv.Status(f.stream); again.State != StateOK || again.CheckpointThrough != st.CheckpointThrough || again.Through < again.CheckpointThrough {
				t.Fatalf("after a crash %+v, before %+v", again, st)
			}
		})
	}
}

// A power cut between a seal and the frame that caused it leaves a sealed last instance.
// One that ended for its bytes may still have room for a small checkpoint, but that goes
// into the next instance, where the budget is fresh.
func TestReviewSealedLastInstance(t *testing.T) {
	limits := segment.OriginLimits{Instance: segment.Limits{Segments: 4096, Bytes: 8000}, Instances: 4}
	r := &Receiver{cfg: Config{OwnLimits: limits}, budget: checkpointBudget(limits), used: map[int]checkpointUse{0: {frames: 1, bytes: 900}}}
	last := segment.OriginInstance{First: 1, Last: 9, Bytes: 7000}
	if r.budgetAllowsIn([]segment.OriginInstance{last}, 658) {
		t.Fatal("the open instance has no budget left")
	}
	last.Sealed = true
	if !r.budgetAllowsIn([]segment.OriginInstance{last}, 658) {
		t.Fatal("the next instance has a fresh budget")
	}
}
