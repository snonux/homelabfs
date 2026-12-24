package receiver

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// loanLab has instances of 16 frames, so a budget of 2 checkpoints each, and a
// loan of 1/32 of the stream: 16 with 32 instances.
func loanLab(t *testing.T, instances int) *lab {
	t.Helper()
	l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: 16, Bytes: 64 << 10}, Instances: instances})
	l.loan = true
	l.open()
	return l
}

// confirm delivers one more frame of f and flushes.
func (l *lab) confirm(f *foreign) Status {
	l.t.Helper()
	l.ingest(f.next())
	l.flush()
	return l.rcv.Status(f.stream)
}

func (l *lab) checkpoints() (n int) {
	l.t.Helper()
	for _, r := range l.ownFrames() {
		if _, ok := r.Payload.(record.NormalFrontier); ok {
			n++
		}
	}
	return n
}

// A replica that writes nothing itself goes on confirming when the budget of
// its only instance is used up (task sc5). The failure to survive: no trim
// makes room for as long as a node is away, the others write on, and the
// replica loses power again and again. It claims nothing after a crash that it
// does not hold, and keeps 27/32 of its stream for its own writes.
func TestQuietReplicaKeepsConfirming(t *testing.T) {
	const frames, instances = 16, 32
	l := loanLab(t, instances)
	f := newForeign(t, origins[0])
	confirm := func() Status {
		if len(f.frames)%5 == 4 { // the loan is counted from the stream, not from memory
			l.sim.Crash()
			l.open()
			if st := l.rcv.Status(f.stream); st.State != StateOK || st.CheckpointThrough > st.Through {
				t.Fatalf("after a crash: %+v", st)
			}
		}
		return l.confirm(f)
	}
	for n := uint64(1); n <= frames; n++ {
		if st := confirm(); st.CheckpointThrough != n || st.Blocked {
			t.Fatalf("frame %d is durable but not confirmed, with %d of %d places free: %+v", n, frames*instances-len(l.ownFrames()), frames*instances, st)
		}
	}
	for range 4 * frames { // nobody trims: the limit must hold
		confirm()
	}
	if st := l.rcv.Status(f.stream); !st.Blocked || st.State != StateOK {
		t.Fatalf("no limit reached, or not shown: %+v", st)
	}
	if n, limit := l.checkpoints(), 2*len(l.own.Instances())+frames*instances/32; n != limit {
		t.Fatalf("%d checkpoints in %d instances, want %d", n, len(l.own.Instances()), limit)
	}
	fillOwn(t, l, frames*instances) // every other place takes an own write
}

// Without the loan the limit is the budget of the instance, as before.
func TestNoLoanByDefault(t *testing.T) {
	l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: 16, Bytes: 64 << 10}, Instances: 32})
	f := newForeign(t, origins[0])
	for range 10 {
		l.confirm(f)
	}
	if st := l.rcv.Status(f.stream); !st.Blocked || st.CheckpointThrough != 2 || l.checkpoints() != 2 {
		t.Fatalf("%+v, %d checkpoints", st, l.checkpoints())
	}
}

// A used-up loan stops only what is above the budget: after own writes began
// the next instance, that one's budget is there as ever.
func TestUsedUpLoanLeavesTheBudget(t *testing.T) {
	l := loanLab(t, 4) // a loan of 2
	f := newForeign(t, origins[0])
	for range 8 {
		l.confirm(f)
	}
	if n := l.checkpoints(); n != 4 || !l.rcv.Status(f.stream).Blocked {
		t.Fatalf("%d checkpoints, want the budget and the loan", n)
	}
	fillOwn(t, l, 16)
	for range 8 {
		l.confirm(f)
	}
	if n := l.checkpoints(); n != 6 || !l.rcv.Status(f.stream).Blocked {
		t.Fatalf("%d checkpoints after own writes, want two more", n)
	}
}

// A trim gives back what the released instances had borrowed, at once and after
// a restart.
func TestTrimGivesTheLoanBack(t *testing.T) {
	for _, restart := range []bool{false, true} {
		l := loanLab(t, 4)
		f := newForeign(t, origins[0])
		for range 8 {
			l.confirm(f)
		}
		fillOwn(t, l, 17)
		l.confirm(f)
		if st := l.rcv.Status(f.stream); st.CheckpointThrough != 9 {
			t.Fatalf("no checkpoint in the second instance: %+v", st)
		}
		trimOwn(t, l, 16)
		if restart {
			l.sim.Crash()
			l.open()
		}
		before := l.checkpoints()
		for range 8 {
			l.confirm(f)
		}
		if n := l.checkpoints() - before; n != 3 { // one left of the budget, and the loan
			t.Fatalf("restart %v: %d checkpoints after the trim, want 3", restart, n)
		}
	}
}

// The loan has a bound in bytes too: large checkpoints use it up although few.
func TestLoanBoundInBytes(t *testing.T) {
	r := &Receiver{cfg: Config{CheckpointLoan: true, OwnLimits: segment.OriginLimits{Instance: segment.Limits{Segments: 4096, Bytes: 3200}, Instances: 2}}}
	r.budget = checkpointBudget(r.cfg.OwnLimits) // 512 frames, 400 bytes; a loan of 200 bytes
	open := []segment.OriginInstance{{Index: 0, First: 1, Last: 3, Bytes: 500}}
	r.used = map[int]checkpointUse{0: {frames: 2, bytes: 400}}
	if !r.budgetAllowsIn(open, 200) || r.budgetAllowsIn(open, 201) {
		t.Fatal("the loan is not 200 bytes")
	}
}
