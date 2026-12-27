package sequencer_test

import (
	"cmp"
	"errors"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

var errReviewAgain = errors.New("the successor begins from the started recovery")

// takeoverFrom is takeover, but the successor is made from the started recovery that pick
// returns, not from the full replay. No start: the full replay's.
func (w *crashWorld) takeoverFrom(a, b int, pick func(origintxn.RecoverInput, *origintxn.Recovered) *origintxn.Recovered) error {
	w.t.Helper()
	var started *origintxn.Recovered
	var below []uint64 // what a reader sees of the images of the start
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, full *origintxn.Recovered) error {
		if started = pick(in, full); started != nil {
			for _, x := range full.Visible()[:len(full.Visible())-len(started.Visible())] {
				below = append(below, x.ID.Request.Number)
			}
			return errReviewAgain
		}
		return nil
	}
	err := w.takeover(a, b)
	w.fresh = nil
	if !errors.Is(err, errReviewAgain) {
		return err
	}
	w.lineage = w.lineage[:len(w.lineage)-1]
	w.baseline = started.Baseline()
	err = w.tryInstall(w.authority, started)
	w.plans.visible = slices.Concat(below, w.plans.visible)
	return err
}

// Review of slice 5e: every successor in a chain begins from a recovery that started at a
// checkpoint, never from the full replay. A writes itself, requests are rejected, sessions are
// retired and closed, authorities die in a run. No answer changes, and each later full replay
// takes the chain that such successors wrote and has the same next checkpoint.
// HFS_REVIEW_5E is the number of histories.
func TestReview5eSuccessorsOfStartsGoOn(t *testing.T) {
	seeds, err := strconv.Atoi(cmp.Or(os.Getenv("HFS_REVIEW_5E"), "3"))
	if err != nil {
		t.Fatal(err)
	}
	began, own, open, closed, rejected := 0, 0, 0, 0, 0
	for seed := range uint64(seeds) {
		r := rand.New(rand.NewPCG(seed, 99)) //nolint:gosec // a seeded history
		w := newCrashWorld(t, simulated(t, seed, vfs.Lose))
		w.ownWrites, w.others = true, true
		w.settle()
		w.setup(w.nodes[inO1])
		w.settle()
		var starts []startEnd
		number, floor := uint64(0), uint64(0)
		for link := range 5 {
			for range r.IntN(3) {
				o := w.nodes[[]int{inO1, inO2}[r.IntN(2)]]
				w.settle()
				if s := w.seq.Session(w.session); !s.Open || !s.Settled {
					break
				}
				w.write(w.nodes[[]int{inO1, inO2}[r.IntN(2)]])
				w.settle()
				if r.IntN(3) == 0 {
					w.reviewDecline(w.nodes[inO1])
					w.settle()
				}
				number++
				if r.IntN(4) == 0 {
					w.plans.reject = fsapi.TransactionCode(1)
				}
				if r.IntN(2) == 0 {
					o = w.node(w.authority.Sequencer)
				}
				w.rename(o, number)
				w.settle()
				if w.plans.reject != 0 {
					rejected++
				}
				w.plans.reject = 0
				if w.done(number) && r.IntN(3) == 0 && number > floor {
					if err := w.seq.RetireSession(o.launch, w.op(o), w.session, number); err != nil {
						t.Fatal(err)
					}
					floor = number
					w.settle()
				}
				if r.IntN(3) == 0 {
					other := w.session
					other.Nonce = uid(byte(100 + number))
					if err := w.seq.OpenSession(o.launch, w.op(o), other, record.Credentials{UID: 1000, GID: 1000}); err != nil {
						t.Fatal(err)
					}
					w.settle()
					if r.IntN(2) == 0 {
						if err := w.seq.CloseSession(o.launch, w.op(o), other); err != nil && w.seq.SessionOpen(other) {
							t.Fatal(err)
						}
						w.settle()
						closed++
					}
				}
			}
			alone := r.IntN(2) == 0
			if alone { // A's own writes do not pass B's role here: they come last, and B dies with A
				w.settle()
				for range 1 + r.IntN(3) {
					w.ownWrite(r.IntN(3) > 0)
				}
			} else if r.IntN(3) > 0 {
				w.settle()
				if s := w.seq.Session(w.session); s.Open && s.Settled {
					number++
					w.rename(w.nodes[inO1], number)
					for range r.IntN(70) {
						w.move()
					}
				}
			}
			w.crash(w.node(w.authority.Sequencer))
			if alone {
				w.crash(w.node(w.authority.OwnerPartner))
			}
			err := w.takeoverFrom([]int{inC, inA}[link%2], inB, func(in origintxn.RecoverInput, full *origintxn.Recovered) *origintxn.Recovered {
				own += len(full.OwnWrites())
				last, ok := w.capturedEnd(in, full)
				var next *origintxn.Start
				if ok {
					var err error
					if next, err = w.startable(last, in, full); err != nil {
						if len(last.checkpoint.Mixed.Open) == 0 {
							t.Fatalf("seed %d: %v", seed, err)
						}
						open++
					}
				}
				if next != nil {
					defer func() { starts = append(starts, startEnd{last, next}) }()
				}
				var got *origintxn.Recovered
				for _, e := range starts {
					bare := w.startedAt(in, e.at, e.start)
					var err error
					if got, err = origintxn.Recover(bare); err != nil {
						t.Fatalf("seed %d, start %d of %d: %v", seed, e.at, len(in.Predecessors), err)
					}
					sameHistory(t, "review", e.start, got, full)
					if !reflect.DeepEqual(openOnes(got), openOnes(full)) {
						t.Fatalf("seed %d: open %+v, full replay %+v", seed, openOnes(got), openOnes(full))
					}
					if next != nil {
						if again, err := w.startable(last, bare, got); err != nil || again.Digest != next.Digest {
							t.Fatalf("seed %d: the next start differs: %v", seed, err)
						}
					}
				}
				if len(starts) == 0 {
					return nil
				}
				began++
				e := starts[r.IntN(len(starts))]
				if got, err = origintxn.Recover(w.startedAt(in, e.at, e.start)); err != nil {
					t.Fatal(err)
				}
				return got
			})
			if err != nil {
				t.Fatalf("seed %d, link %d: %v", seed, link, err)
			}
			if r.IntN(4) > 0 {
				w.settle()
				for n := uint64(1); n <= number; n++ { // tell: no answer changes
					if _, asked := w.requests[n]; asked {
						w.rename(w.nodes[inO2], n)
						w.settle()
					}
				}
				if err := w.seq.Err(); err != nil {
					t.Fatalf("seed %d: %v, %s", seed, err, w.errs())
				}
			}
		}
	}
	t.Logf("%d successors of a start, %d own writes, %d ends with an open transaction, %d closed, %d rejected", began, own, open, closed, rejected)
	if began == 0 || own == 0 || closed == 0 {
		t.Fatal("the histories do not show what the test is for")
	}
}

// openOnes are the transactions that the successor goes on with, whole.
func openOnes(r *origintxn.Recovered) (out []origintxn.RecoveredTransaction) {
	for _, x := range r.Transactions() {
		if x.Outcome == nil {
			out = append(out, origintxn.RecoveredTransaction{ID: x.ID, Original: x.Original, Creds: x.Creds, Operation: x.Operation, Origin: x.Origin, Action: x.Action, Commit: x.Commit, Code: x.Code, Term: x.Term, Plan: x.Plan})
		}
	}
	return out
}

// ownWrite carries an ordinary write of A's own, or its decline, to the end. Its memory is B,
// whose acceptances are only in B's RAM, so no journal gets them.
func (w *crashWorld) ownWrite(commit bool) {
	w.t.Helper()
	a, b := w.node(w.authority.Sequencer), w.node(w.authority.OwnerPartner)
	w.write(a)
	if e, err := w.machine.Step(w.t.Context()); err != nil || e.Kind != sequencer.Granted {
		w.t.Fatalf("%+v %v", e, err)
	}
	sent := w.f.net.last(w.t, "grant")
	ref, g := decodeGrant(w.t, sent.frame)
	stream := w.journal(a.launch.Node, volume)
	put := func(payload any) (out record.NormalRef, raw []byte) {
		if err := a.place(volume, func(at uint64) ([]byte, record.NormalRef, error) {
			out, raw = w.f.encode(stream, a.launch, at, g.Operation, payload)
			return raw, out, nil
		}); err != nil {
			w.t.Fatal(err)
		}
		return out, raw
	}
	accept := func(phase uint8, target record.NormalRef) record.NormalRef {
		ram := w.journal(b.launch.Node, volume)
		ram.Journal[0] = 0x78
		m := record.MemoryAcceptance{Grant: ref, Slot: g.Slot, Origin: g.Origin, Recipient: g.Recipient, Phase: phase, Target: target, Dependencies: []record.NormalRef{target}}
		if phase > 1 {
			m.DurableThrough = target.Sequence
		}
		out, _ := w.f.encode(ram, b.launch, 3*g.Slot.Serial+uint64(phase), g.Operation, m)
		return out
	}
	covers := func(last record.NormalRef) []record.SourceCoverage {
		return []record.SourceCoverage{{Stream: last.Stream, Holder: a.launch, Through: last.Sequence, Last: last}}
	}
	fragment, _ := put(record.OriginFragment{GrantBytes: sent.frame})
	prepared := accept(1, ref)
	c, value := record.OriginChoice{Grant: ref, Slot: g.Slot, Choice: 1, Prepared: &prepared, Fragment: []record.NormalRef{fragment}}, g.Result
	if !commit {
		c.Choice, c.Prepared, value = 2, nil, g.NoEffectResult
	}
	choice, _ := put(c)
	if err := w.machine.Choose(w.t.Context(), sequencer.Choice{Grant: ref, Choice: choice, Acceptance: accept(2, choice), Sources: covers(choice)}); err != nil {
		w.t.Fatal(err)
	}
	cut, err := record.NormalReference(w.f.net.last(w.t, "selected").frame)
	if err != nil {
		w.t.Fatal(err)
	}
	result, raw := put(record.NormalResult{Grant: ref, Selected: record.SelectedRef{Slot: g.Slot, Certificate: cut}, Value: value})
	if err := w.machine.Protect(w.t.Context(), sequencer.Protected{Result: raw, ResultAccept: accept(3, result), Sources: covers(result)}); err != nil {
		w.t.Fatal(err)
	}
	w.settle()
}

// Two things that no other test of the slice notices when they are gone: a recovery from a
// start hands on every copy and place of the authorities that it does not read, the copies
// first; and it refuses a claim, behind the start, of a request that the start has retired.
func TestReview5eAStartReleasesNothingAndKnowsTheRetired(t *testing.T) {
	w := newCrashWorld(t, simulated(t, 5, vfs.Lose))
	w.ownWrites, w.others = true, true
	w.settle()
	w.setup(w.nodes[inO1])
	w.settle()
	w.rename(w.nodes[inO1], 1)
	w.settle()
	var start *origintxn.Start
	w.crash(w.node(w.authority.Sequencer))
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, full *origintxn.Recovered) error {
		end, ok := w.capturedEnd(in, full)
		if !ok {
			t.Fatal("no place for a checkpoint")
		}
		var err error
		start, err = w.startable(end, in, full)
		return err
	}
	if err := w.takeover(inC, inB); err != nil {
		t.Fatal(err)
	}
	kept := w.recovered.Volatile() // what the first recovery had made durable
	w.settle()
	w.rename(w.nodes[inO1], 2)
	w.settle()
	w.crash(w.node(w.authority.Sequencer))
	asked := false
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, _ *origintxn.Recovered) error {
		asked = true
		in.Start = start
		in.Equivalents = slices.DeleteFunc(slices.Clone(in.Equivalents), func(x origintxn.Equivalent) bool { return x.Authority == start.Checkpoint.Manifest.Authority })
		in.Equivalents = append(in.Equivalents, kept...)
		got, err := origintxn.Recover(in)
		if err != nil {
			t.Fatal(err)
		}
		on, places := got.Volatile(), 0
		for _, x := range kept {
			if !slices.ContainsFunc(on, func(y origintxn.Equivalent) bool { return reflect.DeepEqual(x, y) }) {
				t.Errorf("the start released what was kept of %x under its authority (a place: %v)", x.Missing[:4], x.EndsAt != nil)
			}
			if x.EndsAt != nil {
				places++
			}
		}
		if places == 0 || places == len(kept) {
			t.Errorf("%d places of %d kept: the test needs both", places, len(kept))
		}
		if !slices.IsSortedFunc(on, func(a, b origintxn.Equivalent) int {
			return cmp.Compare(place(a), place(b))
		}) {
			t.Error("a place comes before a copy")
		}

		c := start.Checkpoint
		c.Mixed.Sessions = slices.Clone(c.Mixed.Sessions)
		c.Mixed.Sessions[0].Floors = []record.MixedFloor{{Operation: uid(77), Floor: 2}}
		d, err := record.MixedClosureCheckpointDigest(c)
		if err != nil {
			t.Fatal(err)
		}
		in.Start = &origintxn.Start{Checkpoint: c, Digest: d}
		if _, err := origintxn.Recover(in); !errors.Is(err, origintxn.ErrContradiction) {
			t.Errorf("request 2 was retired below the start and claimed behind it: %v", err)
		}
		return nil
	}
	if err := w.takeover(inA, inB); err != nil || !asked {
		t.Fatal(asked, err)
	}
}

func place(x origintxn.Equivalent) int {
	if x.EndsAt != nil {
		return 1
	}
	return 0
}
