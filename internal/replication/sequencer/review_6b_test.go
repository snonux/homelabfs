package sequencer_test

import (
	"cmp"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Independent review of r15 slice 6b. The disks here are read by survey.Seal, as a daemon reads
// them, and hold copies of other nodes' journals.

// review6bDisks are the frames that each node has on its disk: its own journals and copies of others'.
type review6bDisks struct {
	own, copies map[record.UUID][][]byte
	gone        map[record.UUID]bool // no journal and no witness
}

func review6bSplit(t *testing.T, frames [][]byte) (order []record.OriginStream, out map[record.OriginStream][][]byte) {
	t.Helper()
	out = map[record.OriginStream][][]byte{}
	for _, raw := range frames {
		ref, err := record.NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		if out[ref.Stream] == nil {
			order = append(order, ref.Stream)
		}
		out[ref.Stream] = append(out[ref.Stream], raw)
	}
	return order, out
}

// review6bRead are the disks of in, with a copy at B of every journal of A.
func review6bRead(in origintxn.RecoverInput) review6bDisks {
	d := review6bDisks{own: map[record.UUID][][]byte{}, copies: map[record.UUID][][]byte{}, gone: map[record.UUID]bool{}}
	for _, j := range in.Journals {
		d.own[j.Node] = j.Frames
	}
	for _, j := range in.Journals {
		for _, a := range in.Predecessors {
			if j.Node == a.Sequencer.Node && len(d.copies[a.OwnerPartner.Node]) == 0 {
				d.copies[a.OwnerPartner.Node] = slices.Clone(j.Frames)
			}
		}
	}
	return d
}

func (d review6bDisks) clone() review6bDisks {
	out := review6bDisks{own: map[record.UUID][][]byte{}, copies: map[record.UUID][][]byte{}, gone: map[record.UUID]bool{}}
	for n, f := range d.own {
		out.own[n] = slices.Clone(f)
	}
	for n, f := range d.copies {
		out.copies[n] = slices.Clone(f)
	}
	for n := range d.gone {
		out.gone[n] = true
	}
	return out
}

// sealed is in with the journals and witnesses that the disks give.
func (d review6bDisks) sealed(t *testing.T, in origintxn.RecoverInput) origintxn.RecoverInput {
	t.Helper()
	nodes := []record.UUID{}
	for _, j := range in.Journals {
		nodes = append(nodes, j.Node)
	}
	in.Journals, in.Witnesses = nil, nil
	for _, n := range nodes {
		if d.gone[n] {
			continue
		}
		in.Journals = append(in.Journals, origintxn.Journal{Node: n, Frames: d.own[n]})
		order, own := review6bSplit(t, d.own[n])
		also, copies := review6bSplit(t, d.copies[n])
		lives := []record.Launch{}
		for _, raw := range d.own[n] {
			if ref, _ := record.NormalReference(raw); !slices.Contains(lives, ref.Creator) {
				lives = append(lives, ref.Creator)
			}
		}
		if len(lives) == 0 {
			lives = append(lives, record.Launch{Node: n, Incarnation: uid(0xfd)})
		}
		for _, a := range in.Predecessors {
			hash, err := record.NormalAuthorityHash(a)
			if err != nil {
				t.Fatal(err)
			}
			disk := survey.Disk{Reporter: lives[0], Lifetimes: lives}
			x := origintxn.Witness{Authority: hash}
			for _, s := range order {
				disk.Journals = append(disk.Journals, survey.Journal{Stream: s, Frames: own[s]})
				for _, raw := range own[s] {
					ref, _ := record.NormalReference(raw)
					r, _ := record.DecodeNormal(raw)
					h, phase := record.PhaseGrant(r.Payload)
					if g, ok := r.Payload.(record.NormalGrant); ok {
						h.Slot, phase = g.Slot, true
					}
					if phase && ref.Creator == a.Sequencer && h.Slot.Authority == hash {
						x.Ledger = append(x.Ledger, raw)
					}
				}
			}
			for _, s := range also {
				disk.Journals = append(disk.Journals, survey.Journal{Stream: s, Frames: copies[s]})
			}
			report, err := survey.Seal(a, record.TransitionPromise{PredecessorAuthority: hash}, disk)
			if err != nil {
				t.Fatal(err)
			}
			x.Disk = report.Disk
			in.Witnesses = append(in.Witnesses, x)
		}
	}
	return in
}

// trimmed drops from every disk and copy what lies below the start s: with last the frame at each cut stays.
func (d review6bDisks) trimmed(t *testing.T, in origintxn.RecoverInput, at int, s *origintxn.Start, last bool) (review6bDisks, origintxn.RecoverInput) {
	t.Helper()
	cuts := map[record.OriginStream]uint64{}
	for _, x := range s.Checkpoint.Manifest.Sources {
		cuts[x.Stream] = x.Through
	}
	rest := func(frames [][]byte) [][]byte {
		return slices.DeleteFunc(slices.Clone(frames), func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			through := cuts[ref.Stream]
			return ref.Stream.Epoch < in.Predecessors[at].Volumes[0].Epoch || ref.Sequence < through || ref.Sequence == through && !last
		})
	}
	d = d.clone()
	for n := range d.own {
		d.own[n] = rest(d.own[n])
	}
	for n := range d.copies {
		d.copies[n] = rest(d.copies[n])
	}
	in.Start, in.Baseline = s, record.Hash{0xee}
	in.Equivalents = slices.Clone(in.Equivalents)
	for i := range in.Equivalents {
		in.Equivalents[i].Frames = rest(in.Equivalents[i].Frames)
	}
	for _, a := range in.Predecessors[:at] {
		h, _ := record.NormalAuthorityHash(a)
		in.Equivalents = slices.DeleteFunc(in.Equivalents, func(e origintxn.Equivalent) bool { return e.Authority == h })
	}
	return d, in
}

// review6bDiffer says what two recoveries differ in; the start may know of more unchosen grants and nodes.
func review6bDiffer(s *origintxn.Start, got, full *origintxn.Recovered) string {
	for what, x := range map[string][2]any{
		"baseline": {got.Baseline(), full.Baseline()}, "generation": {got.Generation(), full.Generation()},
		"sessions": {got.Sessions(), full.Sessions()}, "affinity": {got.Affine(), full.Affine()},
		"operations": {got.Operations(), full.Operations()}, "answers": {answers(got, s), answers(full, s)}, "open": {openOnes(got), openOnes(full)},
	} {
		if !reflect.DeepEqual(x[0], x[1]) {
			return fmt.Sprintf("%s: %v, the full replay %v", what, x[0], x[1])
		}
	}
	next := record.SelectedRef{Slot: record.OrderedSlot{Serial: 1}}
	a, errA := got.StartFacts(next, startImages)
	b, errB := full.StartFacts(next, startImages)
	if errA == nil && errB == nil {
		a.Highest, a.Start.Alive = b.Highest, b.Start.Alive
	}
	if errA == nil && errB != nil && len(full.Unledgered()) > len(got.Unledgered()) {
		return "" // nobody has the ledger of an authority below the start, which is not read
	}
	if (errA == nil) != (errB == nil) || !reflect.DeepEqual(a, b) {
		return fmt.Sprintf("next start: %+v %v, the full replay %+v %v", a, errA, b, errB)
	}
	return ""
}

// Evidence in random shapes: disks that lost their ends, disks and journals that are gone, copies of
// the memory holders with and without the disk, places where an earlier recovery ended, disks with
// and without copies of A's journal, in any of three authorities at once. A recovery from a start
// inside one of them never gives another history than the full replay, and never takes what that
// one calls a contradiction. What the full replay takes it refuses only because an own journal ends
// below its cut (part 12, item 8; see TestReview6bALostEndBelowTheCutThatIsThereAgain).
// HFS_REVIEW_6B is the number of shapes for each history.
func TestReview6bRandomEvidence(t *testing.T) {
	shapes, err := strconv.Atoi(cmp.Or(os.Getenv("HFS_REVIEW_6B"), "10"))
	if err != nil {
		t.Fatal(err)
	}
	tally := map[string]int{}
	for seed := uint64(20); seed < 22; seed++ {
		r := rand.New(rand.NewPCG(seed, 5)) //nolint:gosec // seeded
		review6aHistory(t, seed, 3, func(w *crashWorld, in origintxn.RecoverInput) {
			in.Equivalents = nil
			for _, a := range in.Predecessors {
				in.Gone = append(in.Gone, a.Sequencer, a.OwnerPartner)
			}
			honest := review6bRead(in)
			truth, err := origintxn.Recover(honest.sealed(t, in))
			if err != nil {
				t.Fatal(err)
			}
			nodes := []record.UUID{}
			for _, j := range in.Journals {
				nodes = append(nodes, j.Node)
			}
			starts := make([][]*origintxn.Start, len(in.Predecessors)) // four of each authority
			for at := range starts {
				n := len(review5fKinds(t, in, at))
				for try := 0; n > 0 && try < 30 && len(starts[at]) < 4; try++ {
					if p, ok := review6aPlace(t, in, at, uint64(1+r.IntN(n))); ok { //nolint:gosec // small
						if s, _, err := w.startInside(runningEvidence(t, in, at), p); err == nil {
							starts[at] = append(starts[at], s)
						}
					}
				}
			}
			for range shapes {
				at := r.IntN(len(in.Predecessors))
				if len(starts[at]) == 0 {
					continue
				}
				s := starts[at][r.IntN(len(starts[at]))]
				d, x, what := honest.clone(), in, ""
				for range 1 + r.IntN(3) {
					n, i := nodes[r.IntN(len(nodes))], r.IntN(len(in.Predecessors))
					a := in.Predecessors[i]
					hash, _ := record.NormalAuthorityHash(a)
					switch r.IntN(6) {
					case 0, 1:
						stream, drop := streamUnder(a, n, []record.UUID{volume, second}[r.IntN(2)]), 1+r.IntN(6)
						_, own := review6bSplit(t, d.own[n])
						from := len(own[stream]) - drop
						d.own[n] = slices.DeleteFunc(d.own[n], func(raw []byte) bool {
							ref, _ := record.NormalReference(raw)
							return ref.Stream == stream && int(ref.Sequence) > from //nolint:gosec // small
						})
						what += fmt.Sprintf(" %x lost %d under %d,", n[14:], drop, i)
					case 2:
						d.gone[n] = true
						x = w.copied(x, false, n)
						what += fmt.Sprintf(" %x is a copy only,", n[14:])
					case 3:
						x = w.copied(x, false, n)
						what += fmt.Sprintf(" and a copy of %x,", n[14:])
					case 4:
						last := uint64(len(review5fKinds(t, in, i)))
						last -= min(last, uint64(max(0, r.IntN(6)-3))) //nolint:gosec // small
						x.Equivalents = append(slices.Clone(x.Equivalents), origintxn.Equivalent{Authority: hash, Holder: a.Sequencer, Missing: nodes[slices.IndexFunc(nodes, func(m record.UUID) bool { return m != a.Sequencer.Node })], EndsAt: &last})
						what += fmt.Sprintf(" %d ended at %d,", i, last)
					case 5:
						d.copies = nil
						what += " no copies on disks,"
					}
				}
				name := fmt.Sprintf("seed %d, start %d at %d:%s", seed, at, s.Checkpoint.Manifest.Cut.Slot.Serial, what)
				full, errF := origintxn.Recover(d.sealed(t, x))
				whole := d.sealed(t, x)
				whole.Start = s
				less, trimmed := d.trimmed(t, x, at, s, true)
				for how, y := range map[string]origintxn.RecoverInput{"whole": whole, "trimmed": less.sealed(t, trimmed)} {
					got, err := origintxn.Recover(y)
					switch {
					case err == nil && errF == nil:
						if diff := review6bDiffer(s, got, full); diff != "" {
							t.Errorf("%s %s: %.400s", name, how, diff)
						}
						tally["the same"]++
					case err == nil && errors.Is(errF, origintxn.ErrContradiction) && at == 0:
						t.Errorf("%s %s: taken, and the full replay: %v", name, how, errF)
					case err == nil:
						if errors.Is(errF, origintxn.ErrContradiction) { // of an authority below the start, which is not read
							tally["only from the start, the full replay finds a contradiction"]++
						}
						if tally["only from the start"]++; got.Baseline() != truth.Baseline() {
							t.Errorf("%s %s: taken with another history than there was; the full replay: %v", name, how, errF)
						}
					case errF == nil:
						if tally["only the full replay"]++; !strings.Contains(err.Error(), "older state") {
							t.Errorf("%s %s: the full replay takes it: %v", name, how, err)
						}
					default:
						tally["both refuse"]++
						if errors.Is(err, origintxn.ErrContradiction) != errors.Is(errF, origintxn.ErrContradiction) {
							tally["both refuse, one a contradiction"]++
						}
					}
				}
			}
		})
	}
	t.Logf("%v", tally)
	if tally["the same"] == 0 {
		t.Fatal("nothing shown")
	}
}

// review6bBehind is the evidence of the recovery right behind authority at.
func review6bBehind(t *testing.T, in origintxn.RecoverInput, at int) origintxn.RecoverInput {
	t.Helper()
	if at+1 == len(in.Predecessors) {
		return in
	}
	out := runningEvidence(t, in, at+1)
	for i, j := range out.Journals {
		out.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
			ref, _ := record.NormalReference(raw)
			return ref.Stream.Epoch > in.Predecessors[at].Volumes[0].Epoch
		})
	}
	return out
}

// A start is made from a prefix, or behind an authority that ended, that itself began at an earlier
// start with nothing left below that one, and so on through all authorities. Each start of such a
// chain is, to the byte, the one that the whole evidence gives, and so is what a recovery from it reads.
func TestReview6bAChainOfStarts(t *testing.T) {
	made, ends := 0, 0
	for seed := uint64(10); seed < 11; seed++ {
		r := rand.New(rand.NewPCG(seed, 71)) //nolint:gosec // seeded
		review6aHistory(t, seed, 4, func(w *crashWorld, in origintxn.RecoverInput) {
			full, err := origintxn.Recover(in)
			if err != nil {
				t.Fatal(err)
			}
			for range 4 {
				have, name := in, fmt.Sprintf("seed %d:", seed)
				for at := range in.Predecessors {
					if r.IntN(4) == 0 {
						continue // a start skips more than one authority
					}
					var s, want *origintxn.Start
					if r.IntN(4) == 0 {
						behind := review6bBehind(t, in, at)
						whole, err := origintxn.Recover(behind)
						if err != nil {
							t.Fatal(err)
						}
						e, ok := w.capturedEnd(behind, whole)
						if !ok || len(e.checkpoint.Mixed.Open) > 0 {
							continue
						}
						if want, err = w.startable(e, behind, whole); err != nil {
							t.Fatal(err)
						}
						less := review6bBehind(t, have, at)
						got, err := origintxn.Recover(less)
						if err != nil {
							t.Fatalf("%s behind %d: %v", name, at, err)
						}
						if s, err = w.startable(e, less, got); err != nil {
							t.Fatalf("%s behind %d: %v", name, at, err)
						}
						ends++
						have = w.startedAt(in, at, s)
						name += fmt.Sprintf(" behind %d,", at)
					} else {
						n := len(review5fKinds(t, in, at))
						if n == 0 {
							continue
						}
						for try := 0; try < 12 && s == nil; try++ {
							p, ok := review6aPlace(t, in, at, uint64(1+r.IntN(n))) //nolint:gosec // small
							if !ok {
								continue
							}
							if want, _, err = w.startInside(runningEvidence(t, in, at), p); err != nil {
								continue
							}
							if s, _, err = w.startInside(runningEvidence(t, have, at), p); err != nil {
								t.Fatalf("%s then %d, slot %d: %v", name, at, p.Cut.Slot.Serial, err)
							}
						}
						if s == nil {
							continue
						}
						made++
						have = w.trimmedTo(in, at, s)
						name += fmt.Sprintf(" %d at %d,", at, s.Checkpoint.Manifest.Cut.Slot.Serial)
					}
					if s.Digest != want.Digest {
						t.Fatalf("%s: the start is not that of the whole evidence", name)
					}
					got, err := origintxn.Recover(have)
					if err != nil {
						t.Fatalf("%s: %v", name, err)
					}
					if s.Checkpoint.Mixed.Inside == nil {
						sameHistory(t, name, s, got, full)
						continue
					}
					sameStart(t, name, s, got, full, false)
				}
			}
		})
	}
	t.Logf("%d starts inside, %d behind an end", made, ends)
}

// The same in authorities that began with a handoff and end with one.
func TestReview6bBehindAHandoff(t *testing.T) {
	h := newHandover(t, true, inA, inA)
	h.take(h.accept)
	h.moreWork(20)
	h.export()
	starts := 0
	w := h.w
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, full *origintxn.Recovered) error {
		for at := range in.Predecessors {
			n := uint64(len(review5fKinds(t, in, at)))
			for k := uint64(1); k <= n; k++ {
				p, ok := review6aPlace(t, in, at, k)
				if !ok {
					continue
				}
				s, _, err := w.startInside(runningEvidence(t, in, at), p)
				if err != nil {
					continue
				}
				starts++
				got, err := origintxn.Recover(w.trimmedTo(in, at, s))
				if err != nil {
					t.Fatalf("authority %d slot %d: %v", at, k, err)
				}
				sameStart(t, fmt.Sprintf("authority %d slot %d", at, k), s, got, full, false)
			}
		}
		return nil
	}
	if err := w.takeover(inA, inB); err != nil {
		t.Fatal(err)
	}
	if starts == 0 {
		t.Fatal("no start")
	}
	t.Logf("%d starts", starts)
}

// Each successor begins from a recovery that started inside an authority, any one before it, with
// nothing left below. No answer changes, and the next full replay takes what they wrote.
func TestReview6bSuccessorsOfAStartInsideGoOn(t *testing.T) {
	began := 0
	for seed := range uint64(3) {
		r := rand.New(rand.NewPCG(seed, 101)) //nolint:gosec // seeded
		w := newCrashWorld(t, simulated(t, seed, vfs.Lose))
		w.ownWrites, w.others = true, true
		w.settle()
		w.setup(w.nodes[inO1])
		w.settle()
		number, floor := uint64(0), uint64(0)
		for link := range 4 {
			for range 1 + r.IntN(2) {
				w.settle()
				if s := w.seq.Session(w.session); !s.Open || !s.Settled {
					break
				}
				w.write(w.nodes[[]int{inO1, inO2}[r.IntN(2)]])
				w.settle()
				number++
				w.rename(w.nodes[inO1], number)
				w.settle()
				if w.done(number) && r.IntN(2) == 0 && number-1 > floor {
					if err := w.seq.RetireSession(w.nodes[inO1].launch, w.op(w.nodes[inO1]), w.session, number-1); err != nil {
						t.Fatal(err)
					}
					floor = number - 1
				}
				w.settle()
				w.write(w.nodes[inO2])
			}
			w.settle()
			if r.IntN(2) == 0 {
				if s := w.seq.Session(w.session); s.Open && s.Settled {
					number++
					w.rename(w.nodes[inO1], number)
					for range r.IntN(70) {
						w.move()
					}
				}
			}
			w.crash(w.node(w.authority.Sequencer))
			err := w.takeoverFrom([]int{inC, inA}[link%2], inB, func(in origintxn.RecoverInput, full *origintxn.Recovered) *origintxn.Recovered {
				for range 20 {
					at := r.IntN(len(in.Predecessors))
					n := len(review5fKinds(t, in, at))
					if n == 0 {
						continue
					}
					p, ok := review6aPlace(t, in, at, uint64(1+r.IntN(n))) //nolint:gosec // small
					if !ok {
						continue
					}
					s, _, err := w.startInside(runningEvidence(t, in, at), p)
					if err != nil {
						continue
					}
					got, err := origintxn.Recover(w.trimmedTo(in, at, s))
					if err != nil {
						t.Fatalf("seed %d link %d authority %d slot %d: %v", seed, link, at, p.Cut.Slot.Serial, err)
					}
					sameStart(t, "goes on", s, got, full, false)
					began++
					return got
				}
				return nil
			})
			if err != nil {
				t.Fatalf("seed %d link %d: %v", seed, link, err)
			}
			w.settle()
			for n := floor + 1; n <= number; n++ {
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
	t.Logf("%d successors", began)
	if began == 0 {
		t.Fatal("none")
	}
}

// review6bWrites is an authority that ends with ordinary writes of O2, and died.
func review6bWrites(t *testing.T, see func(w *crashWorld, in origintxn.RecoverInput, full *origintxn.Recovered)) {
	t.Helper()
	w := review5fWorld(t, review5fFirst)
	for range 3 {
		w.write(w.nodes[inO2])
		w.settle()
	}
	w.review5fEnds(inC, func(in origintxn.RecoverInput, full *origintxn.Recovered) {
		for _, a := range in.Predecessors {
			in.Gone = append(in.Gone, a.Sequencer, a.OwnerPartner)
		}
		see(w, in, full)
	})
}

// The capture for a start reads the journals while A goes on writing them. Here it reads further
// than the prefix, whose facts it gets. No recovery proves a checkpoint of version 3, so whatever
// a capture gives has to be a start that loses nothing.
func TestReview6bACaptureThatReadFurtherThanThePrefix(t *testing.T) {
	review6bWrites(t, func(w *crashWorld, in origintxn.RecoverInput, full *origintxn.Recovered) {
		last := uint64(len(review5fKinds(t, in, 0)))
		for what, c := range map[string]struct{ facts, cut uint64 }{
			"longer sources": {last - 1, last - 1}, "a later cut": {last - 1, last},
		} {
			p, _ := review6aPlace(t, in, 0, c.facts)
			q, _ := review6aPlace(t, in, 0, c.cut)
			r, err := origintxn.RecoverPrefix(runningEvidence(t, in, 0), p)
			if err != nil {
				t.Fatal(err)
			}
			facts, err := r.StartFacts(q.Cut, startImages)
			if err != nil {
				t.Logf("%s: refused by StartFacts: %v", what, err)
				continue
			}
			cp, err := closure.CaptureMixed(w.view(in.Predecessors[0], q.Cut), mixedMeta(), facts)
			if err != nil {
				t.Logf("%s: refused by the capture: %v", what, err)
				continue
			}
			d, err := record.MixedClosureCheckpointDigest(cp)
			if err != nil {
				t.Fatal(err)
			}
			s := &origintxn.Start{Checkpoint: cp, Digest: d}
			disks := review6bRead(in)
			whole := disks.sealed(t, in)
			whole.Start = s
			less, trimmed := disks.trimmed(t, in, 0, s, true)
			for how, x := range map[string]origintxn.RecoverInput{"trimmed": less.sealed(t, trimmed), "all there": whole} {
				got, err := origintxn.Recover(x)
				if err != nil {
					t.Logf("%s, %s: refused by the recovery: %v", what, how, err)
				} else if diff := review6bDiffer(s, got, full); diff != "" {
					t.Errorf("%s, %s: taken (cut %d, issued %d, unresolved %d), and another history without an error: %.300s", what, how, cp.Manifest.Cut.Slot.Serial, cp.Manifest.IssuedThrough, len(cp.Manifest.Unresolved), diff)
				}
			}
		}
	})
}

// A's second certificate for a slot below the start, with another choice or outcome than its first.
func TestReview6bASecondCertificateThatDiffers(t *testing.T) {
	review6bWrites(t, func(w *crashWorld, in origintxn.RecoverInput, _ *origintxn.Recovered) {
		last := uint64(len(review5fKinds(t, in, 0)))
		p, _ := review6aPlace(t, in, 0, last-1)
		s, _, err := w.startInside(runningEvidence(t, in, 0), p)
		if err != nil {
			t.Fatal(err)
		}
		a := in.Predecessors[0].Sequencer.Node
		for i, j := range in.Journals {
			if j.Node != a {
				continue
			}
			var other record.SlotSelection
			var at record.NormalRef
			var op record.UUID
			end := uint64(0)
			for _, raw := range j.Frames {
				ref, _ := record.NormalReference(raw)
				if ref.Stream.Volume != volume {
					continue
				}
				f, _ := record.DecodeNormal(raw)
				if c, ok := f.Payload.(record.SlotSelection); ok && c.Slot.Serial == last-1 {
					other, at, op = c, ref, f.Operation
				}
				end = max(end, ref.Sequence)
			}
			other.Outcome = 3 - other.Outcome
			_, raw := w.f.encode(at.Stream, at.Creator, end+1, op, other)
			in.Journals[i].Frames = append(slices.Clone(j.Frames), raw)
			for n, x := range in.Witnesses {
				if x.Disk.Node == a {
					in.Witnesses[n] = w.withFrame(x, raw)
				}
			}
		}
		_, errF := origintxn.Recover(in)
		if !errors.Is(errF, origintxn.ErrContradiction) {
			t.Fatalf("the full replay: %v", errF)
		}
		if _, err := origintxn.Recover(w.trimmedTo(in, 0, s)); !errors.Is(err, origintxn.ErrContradiction) {
			t.Errorf("the full replay refuses it (%v), a recovery from the start does not: %v", errF, err)
		}
	})
}

// A disk of which the trim took every frame of a journal up to the cut, and nothing lies behind.
// survey.Seal says of such a journal that it ends at zero, as selection.End has it, and that is
// also what a disk in an older state says. So a trim must keep the frame at each cut (part 12,
// items 6 and 8), and without it the recovery waits.
func TestReview6bAJournalThatTheTrimEmptied(t *testing.T) {
	review6bWrites(t, func(w *crashWorld, in origintxn.RecoverInput, full *origintxn.Recovered) {
		in.Equivalents = nil
		disks := review6bRead(in)
		last := uint64(len(review5fKinds(t, in, 0)))
		p, _ := review6aPlace(t, in, 0, last-1)
		s, _, err := w.startInside(runningEvidence(t, in, 0), p)
		if err != nil {
			t.Fatal(err)
		}
		for _, keep := range []bool{true, false} {
			d, x := disks.trimmed(t, in, 0, s, keep)
			got, err := origintxn.Recover(d.sealed(t, x))
			if !keep {
				if !errors.Is(err, origintxn.ErrWaiting) {
					t.Errorf("without the frame at each cut: %v", err)
				}
				continue
			}
			if err != nil {
				t.Errorf("the frame at each cut kept %v: %v", keep, err)
			} else if diff := review6bDiffer(s, got, full); diff != "" {
				t.Errorf("the frame at each cut kept %v: %s", keep, diff)
			}
		}
	})
}

// O2's disk lost its last frames below the cut, and its memory holder A sealed a copy that has
// them: "a lost end that is there again is no loss" (lineage.complete). The other shape: no copy,
// and A's certificates name the lost choices. There the recovery waits, though the full replay goes
// on: a disk that is known to be old does not say how far A went
// (TestReview6bAgainAShortDiskIsNoWitnessForA).
func TestReview6bALostEndBelowTheCutThatIsThereAgain(t *testing.T) {
	review6bWrites(t, func(w *crashWorld, in origintxn.RecoverInput, _ *origintxn.Recovered) {
		in.Equivalents = nil
		disks := review6bRead(in)
		disks.copies = nil
		o := w.nodes[inO2].launch.Node
		last := uint64(len(review5fKinds(t, in, 0)))
		p, _ := review6aPlace(t, in, 0, last)
		s, _, err := w.startInside(runningEvidence(t, in, 0), p)
		if err != nil {
			t.Fatal(err)
		}
		for what, x := range map[string]origintxn.RecoverInput{"a copy": w.copied(in, false, o), "certificates": in} {
			old := disks.clone()
			old.own[o] = old.own[o][:len(old.own[o])-2] // its last choice and result
			less, err := origintxn.Recover(old.sealed(t, x))
			if err != nil {
				t.Errorf("%s: the full replay: %v", what, err)
				continue
			}
			x.Start = s
			got, err := origintxn.Recover(old.sealed(t, x))
			if what == "certificates" {
				if !errors.Is(err, origintxn.ErrWaiting) {
					t.Errorf("%s alone: %v", what, err)
				}
				continue
			}
			if err != nil {
				t.Errorf("%s: the full replay takes it, the recovery from the start: %v", what, err)
			} else if diff := review6bDiffer(s, got, less); diff != "" {
				t.Errorf("%s: %s", what, diff)
			}
		}
	})
}

// A copy that came in whole goes out as it came: the same bytes are one record in a keepstore.
func TestReview6bACopyGoesOutAsItCame(t *testing.T) {
	review6bWrites(t, func(w *crashWorld, in origintxn.RecoverInput, _ *origintxn.Recovered) {
		all := []record.UUID{}
		for _, j := range in.Journals {
			all = append(all, j.Node)
		}
		in.Equivalents = nil
		_, s := w.middle(in, 0)
		in = w.copied(in, false, all...)
		for i, e := range in.Equivalents { // a memory holder retains fragments and choices
			in.Equivalents[i].Frames = slices.DeleteFunc(e.Frames, func(raw []byte) bool {
				ref, _ := record.NormalReference(raw)
				return ref.Kind != record.NormalFragmentKind && ref.Kind != record.NormalChoiceKind
			})
		}
		flat := func(r *origintxn.Recovered) (out []string) {
			for _, e := range r.Volatile() {
				if e.EndsAt == nil {
					out = append(out, fmt.Sprintf("%x: %3d frames %x", e.Missing[14:], len(e.Frames), slices.Concat(e.Frames...)))
				}
			}
			return out
		}
		full, err := origintxn.Recover(in)
		if err != nil {
			t.Fatal(err)
		}
		in.Start = s
		got, err := origintxn.Recover(in)
		if err != nil {
			t.Fatal(err)
		}
		for i, x := range flat(full) {
			if y := flat(got)[i]; x != y {
				t.Errorf("a copy goes out as %.16s and not as it came, %.16s", y, x)
			}
		}
	})
}
