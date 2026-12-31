package normalnode

import (
	"context"
	"fmt"
	"hash"
	"maps"
	"math/rand/v2"
	"reflect"
	"testing"

	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of 8r3: a reading from the marks against one from the first frame, over the same cut, the
// same claims and the same memory.

func (s *streamsSeen) reviewClone() streamsSeen {
	out := streamsSeen{every: s.every, again: s.again, streams: map[record.OriginStream]*streamSeen{}}
	for k, v := range s.streams {
		c := *v
		c.marks = append([]streamMark(nil), v.marks...)
		if v.sums != nil { // a shared one would take the frames of both readings
			c.sums, _ = v.sums.(hash.Cloner).Clone()
		}
		c.reports, c.missed = maps.Clone(v.reports), maps.Clone(v.missed)
		out.streams[k] = &c
	}
	return out
}

// reviewReading is all that a pass takes from one reading of the streams.
type reviewReading struct {
	streams map[record.OriginStream]string
	wanted  map[record.NormalRef]bool
	old     map[record.NormalRef]bool
	floor   string
	from    map[record.OriginStream]uint64
}

func reviewSaid(s ckpt.Stream) string {
	out := fmt.Sprintf("anchor %d through %d", s.Anchor, s.Through())
	if s.Read != nil {
		v := reflect.ValueOf(*s.Read)
		out += fmt.Sprintf(" last %v count %v phase %v", v.FieldByName("last"), v.FieldByName("count"), s.Read.Phase())
	}
	return out
}

// reviewRead reads the streams at the newest cut, or at that of the current checkpoint if again,
// with seen.
func reviewMarksRead(t *testing.T, p *checkpointer, cl *closure, again bool, seen *streamsSeen) (out reviewReading, err error) {
	t.Helper()
	ctx := t.Context()
	a, _, generation, _ := p.r.installedAt()
	defer p.decoded.Hold(nil)
	e, err := p.gather(ctx, a, generation)
	if err != nil {
		return out, err
	}
	var cut clientCut
	if again {
		if e.current == nil {
			return out, nil
		}
		cut = clientCut{SnapshotCut: SnapshotCut{Cut: e.current.Manifest.Cut}}
	} else if cut, err = p.awaitCut(ctx, a, cl); err != nil {
		return out, err
	}
	e.leave = p.leaving(cl, cut.Cut)
	r := e.reader(cut)
	r.seen = seen
	next := cut.next
	if again {
		next = r.covered[e.own.Stream] + 1
	}
	others, own, err := e.readStreams(ctx, r, next)
	if err != nil {
		return out, err
	}
	out.streams = map[record.OriginStream]string{}
	for _, s := range append(others, own) {
		out.streams[s.Stream] = reviewSaid(s)
	}
	out.wanted, out.old = maps.Clone(r.wanted), maps.Clone(r.old)
	if f := r.floor; f != nil {
		out.floor = fmt.Sprintf("%+v", f.base())
		if b := f.base(); b != nil {
			out.floor = fmt.Sprintf("%+v", *b)
		}
	}
	return out, nil
}

// reviewSame compares both readings. If keep, that from the marks counts as one of a pass that then
// failed to publish.
func reviewSame(t *testing.T, what string, p *checkpointer, cl *closure, again, keep bool) (floor bool) {
	t.Helper()
	whole, err := reviewMarksRead(t, p, cl, again, &streamsSeen{})
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	seen := &p.seen
	if !keep {
		c := p.seen.reviewClone()
		seen = &c
	}
	marked, err := reviewMarksRead(t, p, cl, again, seen)
	if err != nil {
		t.Fatalf("%s: from the marks: %v", what, err)
	}
	if !reflect.DeepEqual(whole, marked) {
		for k, v := range whole.streams {
			if v != marked.streams[k] {
				t.Errorf("%s: stream of %v: %s, whole %s", what, k.Origin[:2], marked.streams[k], v)
			}
		}
		for k, v := range whole.wanted {
			if marked.wanted[k] != v {
				t.Errorf("%s: wanted %d of %v: whole %v", what, k.Sequence, k.Stream.Origin[:2], v)
			}
		}
		for k, v := range whole.old {
			if marked.old[k] != v {
				t.Errorf("%s: old %d of %v: whole %v", what, k.Sequence, k.Stream.Origin[:2], v)
			}
		}
		t.Fatalf("%s: they differ; floors %s and %s", what, whole.floor, marked.floor)
	}
	return len(whole.floor) > 10
}

func TestReviewMarksReadTheSame(t *testing.T) {
	for seed := range uint64(8) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			w := newMarksWorld(t, 87500+seed)
			rng := rand.New(rand.NewPCG(seed, 8))
			knobs := streamsSeen{every: []uint64{1, 2, 3, 7, 20}[rng.IntN(5)], again: uint64(1 + rng.IntN(20))}
			w.p.seen = knobs
			node, gate := withGate(w.clientWorld, w.p)
			w.round(8)
			w.mustPass(w.p)
			stale := 0
			did := map[string]int{}
			for n := range 90 {
				what := ""
				switch pick := rng.IntN(12); {
				case pick < 4:
					what = "write"
					if len(w.live()) < 45 {
						w.round(1 + rng.IntN(8))
					}
				case pick < 6:
					what = "pass"
					w.wholeStreams(func() { w.mustPass(w.p) })
				case pick == 6:
					what = "claims stay"
					w.without(func() { _ = w.p.pass(t.Context()) })
				case pick == 7:
					what = "cannot write"
					fail := func(string) error { return errInjected }
					w.disk.step.Store(&fail)
					_ = w.p.pass(t.Context())
					w.disk.step.Store(nil)
				case pick == 8:
					what = "set"
					if err := gate.Close(t.Context(), w.authority.Closure); err != nil {
						t.Fatal(err)
					}
					if rng.IntN(2) == 0 {
						fail := func(string) error { return errInjected }
						w.disk.step.Store(&fail)
					}
					_, err := node.CheckpointCapturer(gate.generation).Capture(t.Context(), w.authority.Closure)
					failed := w.disk.step.Swap(nil) != nil
					if err != nil && !failed {
						t.Fatal(err)
					}
					if err := gate.Open(t.Context(), w.authority.Closure); err != nil {
						t.Fatal(err)
					}
				case pick == 9:
					what = "receiver again"
					w.copies.reopen()
				case pick == 10:
					what = "stale frame"
					// A's memory has a frame that no disk has.
					cl := w.closureOfA()
					refs := cl.frames.Refs()
					if len(refs) > 0 && stale < 6 {
						raw, _ := cl.frames.Frame(refs[rng.IntN(len(refs))])
						r, err := record.DecodeNormal(raw)
						if err != nil {
							t.Fatal(err)
						}
						if r.Observed.Seconds++; r.Sequence > 1 && rng.IntN(3) == 0 {
							r.Sequence--
						}
						if raw, err = record.EncodeNormal(r); err == nil {
							ref, _ := record.NormalReference(raw)
							if err := cl.frames.Retain(ref, raw); err == nil {
								stale++
							}
						}
					}
				default:
					what = "nothing"
				}
				did[what]++
				if _, ok := w.closureOfA().published.Newest(); !ok {
					continue
				}
				if w.p.contradiction != nil {
					t.Fatal(w.p.contradiction)
				}
				keep := rng.IntN(3) == 0
				reviewSame(t, fmt.Sprintf("step %d, %s, new cut", n, what), w.p, w.closureOfA(), false, keep)
				if w.p.store != nil {
					reviewSame(t, fmt.Sprintf("step %d, %s, old cut", n, what), w.p, w.closureOfA(), true, rng.IntN(3) == 0)
				}
			}
			t.Logf("knobs %d %d, slots %d, checkpoint %d, stale %d, %v", knobs.every, knobs.again, w.published(), w.newest().serial(), stale, did)
		})
	}
}

// The same for the lab mount with its floor.
func TestReviewMarksGiveTheSameFloor(t *testing.T) {
	for seed := range uint64(4) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			w, f := newReturnMount(t, 87600+seed, 0)
			rng := rand.New(rand.NewPCG(seed, 9))
			w.p.seen = streamsSeen{every: []uint64{1, 2, 3, 7}[rng.IntN(4)], again: uint64(1 + rng.IntN(9))}
			floors := 0
			for n := range 80 {
				for range rng.IntN(5) {
					if len(w.live()) > 45 {
						break
					}
					if rng.IntN(2) == 0 {
						w.writesSynced(f, "data")
					} else {
						w.ok(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("more")})
					}
				}
				w.net.settle()
				if err := w.copies.feed(roleC, nil); err != nil {
					t.Fatal(err)
				}
				switch rng.IntN(5) {
				case 0, 1:
					if err := w.round(); err != nil {
						t.Fatal(err)
					}
				case 2:
					w.without(func() { _ = w.p.pass(t.Context()) })
				case 3:
					ctx, cancel := context.WithCancel(t.Context())
					at, i := rng.IntN(6), 0
					stop := func(string) error {
						if i++; i > at {
							cancel()
						}
						return nil
					}
					w.disk.step.Store(&stop)
					_ = w.p.pass(ctx)
					w.disk.step.Store(nil)
					cancel()
				}
				if _, ok := w.closureOfA().published.Newest(); !ok {
					continue
				}
				if reviewSame(t, fmt.Sprintf("step %d", n), w.p, w.closureOfA(), false, rng.IntN(3) == 0) {
					floors++
				}
				if w.p.store != nil && reviewSame(t, fmt.Sprintf("step %d again", n), w.p, w.closureOfA(), true, rng.IntN(3) == 0) {
					floors++
				}
			}
			if floors == 0 || w.floor() == nil {
				t.Fatal("no floor was compared")
			}
			t.Logf("%d floors, the last at slot %d of %d", floors, w.floor().Floor.Slot, w.published())
		})
	}
}
