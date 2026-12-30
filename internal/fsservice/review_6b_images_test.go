package fsservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// Independent review of the images of a start inside an authority (r15 slice 6b).

// review6bStart is a start of either version with its images, as they come back from a disk.
type review6bStart struct {
	what  string
	begin func(TransactionRecovery) TransactionRecovery // the evidence with nothing left below
}

// review6bSame compares two histories in all that a successor takes of them.
func review6bSame(got, want *TransactionHistory, floor uint64) string {
	known := func(h *TransactionHistory) string {
		var out []string
		for _, id := range h.recovered.Operations() {
			out = append(out, fmt.Sprintf("operation %x", id))
		}
		for _, id := range h.recovered.Sessions() {
			out = append(out, fmt.Sprintf("session %+v", id))
		}
		for _, x := range h.recovered.Transactions() {
			if x.ID.Request.Number <= floor {
				continue // a start keeps no answer that a floor retired
			}
			o, err := json.Marshal(x.Outcome)
			if err != nil {
				return err.Error()
			}
			out = append(out, fmt.Sprintf("request %d %x %s %d", x.ID.Request.Number, x.ID.Digest, o, x.Action))
		}
		slices.Sort(out)
		return strings.Join(slices.Compact(out), "\n")
	}
	switch {
	case !reflect.DeepEqual(withoutReceipts(got.Images()), withoutReceipts(want.Images())):
		return fmt.Sprintf("other files: %+v, want %+v", got.Images(), want.Images())
	case !slices.Equal(ids(got.Images()), ids(want.Images())):
		return "receipts of other operations"
	case got.Baseline() != want.Baseline():
		return "another baseline"
	case got.Generation() != want.Generation():
		return fmt.Sprintf("generation %d, want %d", got.Generation(), want.Generation())
	case got.recovered.Affine() != want.recovered.Affine():
		return "another affinity"
	case known(got) != known(want):
		return fmt.Sprintf("other operations, sessions or requests:\n%s\nwant\n%s", known(got), known(want))
	}
	return ""
}

func review6bStored(t *testing.T, in TransactionRecovery, images []storage.Snapshot) []storage.Snapshot {
	t.Helper()
	in.Offered = images
	return stored(t, in)
}

// review6bAtEnd is a start at the end of v's authority, proven by the recovery of in, whose history is h.
func review6bAtEnd(t *testing.T, in TransactionRecovery, v closure.View, h *TransactionHistory) *review6bStart {
	t.Helper()
	in.Offered = atAuthority(slices.Clone(h.Images()), v.Authority)
	digests, err := StartImages(in.Offered, in.Limits, in.MaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := h.recovered.StartFacts(v.Cut, digests)
	if errors.Is(err, origintxn.ErrUnsupported) {
		return nil // a transaction is open
	} else if err != nil {
		t.Fatal(err)
	}
	m := look5cCheckpoint(h.Baseline()).Manifest
	cp, err := closure.CaptureMixed(v, closure.Meta{Checkpoint: m.Checkpoint, Baseline: m.Baseline, Catalog: m.Catalog, Payload: m.Payload, Ledgers: m.Ledgers}, facts)
	if err != nil {
		return nil // a slot of the end is open
	}
	in.Evidence.Checkpoint = &cp
	in.Offered = stored(t, in)
	if _, err := RecoverTransactions(t.Context(), in); err != nil {
		t.Fatalf("the proof of a start at an end: %v", err)
	}
	d, err := record.MixedClosureCheckpointDigest(cp)
	if err != nil {
		t.Fatal(err)
	}
	return &review6bStart{fmt.Sprintf("the end of authority %d", len(in.Evidence.Predecessors)), func(x TransactionRecovery) TransactionRecovery {
		return from(x, in, &origintxn.Start{Checkpoint: cp, Digest: d})
	}}
}

// Random renames, links, cancels, retirements and crashes in the middle of a request, over
// lives that each go on from a start of any kind: inside an authority or at its end, made from
// the baseline or from an earlier start of either kind, its images read back from bytes. From
// each start the recovery has what the full replay has, and no answer changes.
func TestReview6bImagesOfStartsOfEveryKindInARow(t *testing.T) {
	tally := map[string]int{}
	for seed := range uint64(3) {
		rng := rand.New(rand.NewPCG(seed, 66)) //nolint:gosec // a seeded history
		f := openTx(t, nil, nil)
		answers, requests := map[uint64]fsapi.TransactionOutcome{}, map[uint64]fsapi.ExecuteRequest{}
		number, floor := uint64(0), uint64(0)
		learn := func(n uint64, out fsapi.TransactionOutcome) {
			t.Helper()
			if (out.State == fsapi.RetiredID) != (n <= floor) {
				t.Fatalf("seed %d: floor %d, request %d: %+v", seed, floor, n, out)
			}
			if out.State != fsapi.Committed && out.State != fsapi.Aborted && (out.State != fsapi.Rejected || !out.Claimed) {
				return
			}
			if old, ok := answers[n]; ok && !reflect.DeepEqual(old, out) {
				t.Fatalf("seed %d: the answer of %d changed: %+v, was %+v", seed, n, out, old)
			}
			answers[n] = out
		}
		var starts []review6bStart
		var sealed []origintxn.Witness
		for life := range 4 {
			for i := range 3 {
				number++
				requests[number] = f.script(rng, number)
				if number == 1 { // a symlink: its text goes through the stored images
					requests[number] = f.request(number, fsapi.Rename, one("d/s"), two("s"), txconformance.User, nil)
				}
				if i < 2 || rng.IntN(4) == 0 {
					learn(number, wait(t, f.Execute(requests[number])))
					continue
				}
				var left atomic.Int64 // the life ends within this request
				left.Store(rng.Int64N(60))
				f.mu.Lock()
				f.at = func(int) bool { return left.Add(-1) < 0 }
				f.mu.Unlock()
				c := f.Execute(requests[number])
				if rng.IntN(3) == 0 {
					f.TransactionService.Cancel(f.identity(number))
				}
				f.idle()
				f.down()
				learn(number, wait(t, c))
				tally["crashed"]++
			}
			f.idle()
			f.down()
			next, in := f.recovery(uid(6), uid(8))
			copy(in.Evidence.Witnesses, sealed)
			v := checkpointEvidence(t, f, &in)
			sealed = slices.Clone(in.Evidence.Witnesses)
			want, err := RecoverTransactions(t.Context(), in)
			if err != nil {
				t.Fatalf("seed %d, life %d: %v", seed, life, err)
			}
			goesOn := want
			check := func(s review6bStart) *TransactionHistory {
				t.Helper()
				got, err := RecoverTransactions(t.Context(), s.begin(in))
				if err != nil {
					t.Fatalf("seed %d, life %d, from %s: %v", seed, life, s.what, err)
				}
				if diff := review6bSame(got, want, floor); diff != "" {
					t.Fatalf("seed %d, life %d, from %s: %s", seed, life, s.what, diff)
				}
				tally["compared"]++
				return got
			}
			for _, s := range starts {
				goesOn = check(s)
			}
			ran := whileItRan(t, in, v)
			var made []review6bStart
			for k := uint64(1); k <= v.Cut.Slot.Serial; k++ {
				p, ok := placeOf(t, v, k)
				if !ok {
					t.Fatalf("no slot %d", k)
				}
				base, name := ran, "the baseline"
				if n := len(starts); n > 0 && rng.IntN(4) > 0 {
					s := starts[rng.IntN(n)]
					base, name = s.begin(ran), "("+s.what+")"
				}
				s, images, err := startInside(t, base, v, p)
				if err == nil && name != "the baseline" {
					// The same prefix from another start: the same files, but other digests, so two
					// nodes that prove from different starts never agree on a checkpoint.
					plain, err := RecoverTransactionPrefix(t.Context(), ran, p)
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(withoutReceipts(plain.Images()), withoutReceipts(images)) || !slices.Equal(ids(plain.Images()), ids(images)) {
						t.Fatalf("seed %d, life %d, slot %d: from %s other files than from the baseline", seed, life, k, name)
					}
					mine, err := StartImages(plain.Images(), in.Limits, in.MaxBytes)
					if err != nil {
						t.Fatal(err)
					}
					kind := "a start inside"
					if strings.HasPrefix(name, "(the end") {
						kind = "a start at an end"
					}
					tally[fmt.Sprintf("made from %s, digests as from the baseline %t", kind, slices.Equal(mine, s.Checkpoint.Mixed.Start.Images))]++
				}
				if errors.Is(err, fsapi.Unsupported) || errors.Is(err, fsapi.Unavailable) && k+1 >= v.Cut.Slot.Serial {
					tally["refused"]++
					continue // inside a run, or a slot that is not over
				} else if err != nil {
					t.Fatalf("seed %d, life %d, slot %d: %v", seed, life, k, err)
				}
				images = review6bStored(t, in, images)
				for _, x := range images {
					if e := x.Image.Position.Epoch; e != v.Authority.Volumes[0].Epoch {
						t.Fatalf("images at epoch %d", e)
					}
				}
				at := life
				start := review6bStart{fmt.Sprintf("slot %d of authority %d, made from %s", k, life+1, name), func(x TransactionRecovery) TransactionRecovery {
					return behindStart(t, x, at, s, images)
				}}
				got := check(start)
				if k == v.Cut.Slot.Serial {
					tally["dead at the place"]++
				}
				if rng.IntN(5) == 0 {
					made = append(made, start)
					goesOn = got
				}
			}
			if rng.IntN(2) == 0 {
				x, h, what := in, want, "the baseline"
				if len(starts) > 0 {
					s := starts[rng.IntN(len(starts))]
					x = s.begin(in)
					if what = "a start inside"; strings.HasPrefix(s.what, "the end") {
						what = "a start at an end"
					}
					if h, err = RecoverTransactions(t.Context(), x); err != nil {
						t.Fatal(err)
					}
				}
				if s := review6bAtEnd(t, x, v, h); s != nil {
					made = append(made, *s)
					tally["an end proven from "+what]++
				}
			}
			starts = append(starts, made...)
			if len(starts) > 6 {
				rng.Shuffle(len(starts), func(i, j int) { starts[i], starts[j] = starts[j], starts[i] })
				starts = starts[:6]
			}
			if err := f.start(next, goesOn); err != nil {
				t.Fatal(err)
			}
			f.resumed()
			for n := uint64(1); n <= number; n++ {
				learn(n, wait(t, f.Execute(requests[n])))
			}
			if rng.IntN(2) == 0 {
				floor = number - 2
				f.wantSession("retired", wait(t, f.retire(floor, false)), fsapi.SessionReady, floor, 0)
			}
		}
		f.down()
	}
	for _, name := range slices.Sorted(maps.Keys(tally)) {
		t.Logf("%s: %d", name, tally[name])
	}
	if tally["compared"] < 60 || tally["crashed"] == 0 {
		t.Fatal("too little was compared")
	}
}

// review6bTwoLives is the evidence behind a second authority that began over a crash, and that
// authority's view. Each of the two has transactions, one that was cancelled among them.
func review6bTwoLives(t *testing.T) (TransactionRecovery, closure.View) {
	t.Helper()
	f := openTx(t, nil, nil)
	link := func(number uint64, name string) {
		t.Helper()
		if got := wait(t, f.Execute(f.request(number, fsapi.Link, one("d/f"), two(name), txconformance.User, nil))); got.State != fsapi.Committed {
			t.Fatalf("link %d: %+v", number, got)
		}
	}
	link(1, "first")
	link(2, "second")
	f.idle()
	var left atomic.Int64
	left.Store(20)
	f.mu.Lock()
	f.at = func(int) bool { return left.Add(-1) < 0 }
	f.mu.Unlock()
	f.Execute(f.request(3, fsapi.Rename, one("d/f"), two("moved"), txconformance.User, nil))
	f.idle()
	f.down()
	next, in := f.recovery(uid(6), uid(8))
	checkpointEvidence(t, f, &in)
	sealed := slices.Clone(in.Evidence.Witnesses)
	h, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.start(next, h); err != nil {
		t.Fatal(err)
	}
	f.resumed()
	link(4, "fourth")
	link(5, "fifth")
	f.idle()
	f.down()
	_, in = f.recovery(uid(6), uid(8))
	copy(in.Evidence.Witnesses, sealed)
	return in, checkpointEvidence(t, f, &in)
}

// Two nodes that have other copies, disks and orders of the same history, and frames behind the
// place or none, make the same images to the byte wherever both get a prefix.
func TestReview6bImagesAreTheSameBytesAtEachNode(t *testing.T) {
	in, v := review6bTwoLives(t)
	ran := whileItRan(t, in, v)
	encoded := func(images []storage.Snapshot) (out []string) {
		for _, s := range images {
			raw, err := storage.EncodeImage(s.Image, in.Limits)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, string(raw))
			for _, d := range s.Data {
				out = append(out, string(d))
			}
		}
		return out
	}
	nodes := map[string]func(*TransactionRecovery, origintxn.Prefix){
		"images from a disk":      func(x *TransactionRecovery, _ origintxn.Prefix) { x.Images = review6bStored(t, *x, x.Images) },
		"images the other way":    func(x *TransactionRecovery, _ origintxn.Prefix) { slices.Reverse(x.Images) },
		"journals the other way":  func(x *TransactionRecovery, _ origintxn.Prefix) { slices.Reverse(x.Evidence.Journals) },
		"witnesses the other way": func(x *TransactionRecovery, _ origintxn.Prefix) { slices.Reverse(x.Evidence.Witnesses) },
		"no copies":               func(x *TransactionRecovery, _ origintxn.Prefix) { x.Evidence.Equivalents = nil },
		"the end of A's first journal in B's copy only": func(x *TransactionRecovery, _ origintxn.Prefix) {
			a := x.Evidence.Predecessors[0]
			ends := map[record.OriginStream]uint64{}
			for _, w := range x.Evidence.Witnesses {
				for _, e := range w.Disk.Ends {
					if e.Stream.Epoch == a.Volumes[0].Epoch && e.Stream.Origin == a.Sequencer.Node {
						ends[e.Stream] = e.Through - 1
					}
				}
			}
			lost := func(raw []byte) bool {
				ref, err := record.NormalReference(raw)
				if err != nil {
					t.Fatal(err)
				}
				end, ok := ends[ref.Stream]
				return ok && ref.Sequence > end
			}
			for i, j := range x.Evidence.Journals {
				x.Evidence.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), lost)
			}
			for i, w := range x.Evidence.Witnesses {
				if w.Disk.Node != a.Sequencer.Node {
					continue
				}
				w.Ledger, w.Disk.Ends = slices.DeleteFunc(slices.Clone(w.Ledger), lost), slices.Clone(w.Disk.Ends)
				for k, e := range w.Disk.Ends {
					if end, ok := ends[e.Stream]; ok {
						e.Through, e.Frames = end, maps.Clone(e.Frames)
						delete(e.Frames, end+1)
						w.Disk.Ends[k] = e
					}
				}
				x.Evidence.Witnesses[i] = w
			}
		},
		"copies twice": func(x *TransactionRecovery, _ origintxn.Prefix) {
			x.Evidence.Equivalents = append(x.Evidence.Equivalents, x.Evidence.Equivalents...)
		},
		"no ledger": func(x *TransactionRecovery, _ origintxn.Prefix) {
			for i := range x.Evidence.Witnesses {
				x.Evidence.Witnesses[i].Ledger = nil
			}
		},
		"nothing behind the place": func(x *TransactionRecovery, p origintxn.Prefix) {
			for i, j := range x.Evidence.Journals {
				x.Evidence.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
					ref, err := record.NormalReference(raw)
					if err != nil {
						t.Fatal(err)
					}
					return slices.ContainsFunc(p.Sources, func(s record.SourceCut) bool { return s.Stream == ref.Stream && ref.Sequence > s.Through })
				})
			}
		},
	}
	for i := range ran.Evidence.Witnesses {
		nodes[fmt.Sprintf("without witness %d", i)] = func(x *TransactionRecovery, _ origintxn.Prefix) {
			x.Evidence.Witnesses = slices.Delete(x.Evidence.Witnesses, i, i+1)
		}
	}
	tally := map[string]int{}
	for k := uint64(1); k <= v.Cut.Slot.Serial; k++ {
		p, ok := placeOf(t, v, k)
		if !ok {
			t.Fatalf("no slot %d", k)
		}
		first, err := RecoverTransactionPrefix(t.Context(), ran, p)
		if err != nil {
			continue
		}
		facts, err := first.StartFacts()
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range first.Images() {
			for i, r := range x.Image.Receipts {
				if r.Sequence != uint64(i)+1 || r.Sequence > x.Image.Position.Sequence { //nolint:gosec // small
					t.Fatalf("slot %d: receipt %d has sequence %d of %d", k, i, r.Sequence, x.Image.Position.Sequence)
				}
			}
		}
		for name, edit := range nodes {
			x := ran
			x.Images, x.Evidence.Journals = slices.Clone(x.Images), slices.Clone(x.Evidence.Journals)
			x.Evidence.Witnesses, x.Evidence.Equivalents = slices.Clone(x.Evidence.Witnesses), slices.Clone(x.Evidence.Equivalents)
			edit(&x, p)
			second, err := RecoverTransactionPrefix(t.Context(), x, p)
			if err != nil {
				if !errors.Is(err, fsapi.Unavailable) && (!errors.Is(err, fsapi.Stale) || !strings.HasPrefix(name, "the end")) { // P's grants name another history
					t.Errorf("slot %d, %s: %v", k, name, err)
				}
				tally[fmt.Sprintf("%s: waits: %.200v", name, err)]++
				continue
			}
			tally[name+": the same"]++
			if !slices.Equal(encoded(second.Images()), encoded(first.Images())) {
				t.Errorf("slot %d, %s: other bytes", k, name)
			}
			if other, err := second.StartFacts(); err != nil && !errors.Is(err, fsapi.Unsupported) {
				t.Error(err)
			} else if err != nil {
				tally[name+": no start"]++
			} else if !reflect.DeepEqual(other, facts) {
				tally[name+": other facts"]++
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(tally)) {
		t.Logf("%s: %d", name, tally[name])
	}
}

// No other images than those of the prefix come through StartInside or RecoverTransactions, and
// no start of another version or place.
func TestReview6bImagesOfAnotherPlaceAreRefused(t *testing.T) {
	in, v := review6bTwoLives(t)
	ran := whileItRan(t, in, v)
	type made struct {
		p      origintxn.Prefix
		x      *TransactionPrefix
		start  *origintxn.Start
		images []storage.Snapshot
	}
	var all []made
	for k := uint64(1); k <= v.Cut.Slot.Serial; k++ {
		p, _ := placeOf(t, v, k)
		s, images, err := startInside(t, ran, v, p)
		if err != nil {
			continue
		}
		x, err := RecoverTransactionPrefix(t.Context(), ran, p)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, made{p, x, s, images})
	}
	last := len(all) - 1
	if last < 2 || reflect.DeepEqual(all[0].images, all[last].images) {
		t.Fatalf("%d starts", len(all))
	}
	stale := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, fsapi.Stale) && !errors.Is(err, fsapi.Invalid) && !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("%s: %v", what, err)
		}
	}
	for i, m := range all {
		for j, o := range all {
			if i == j {
				continue
			}
			_, err := m.x.StartInside(o.start.Checkpoint)
			stale("the checkpoint of another place", err)
			if !reflect.DeepEqual(m.images, o.images) {
				cp, start := m.start.Checkpoint, *m.start.Checkpoint.Mixed.Start
				start.Images = o.start.Checkpoint.Mixed.Start.Images
				cp.Mixed.Start = &start
				_, err := m.x.StartInside(cp)
				stale("this place with the images of another", err)
				_, err = RecoverTransactions(t.Context(), behindStart(t, in, 1, m.start, o.images))
				stale("a recovery over the images of another place", err)
			}
		}
	}
	m := all[last/2]
	used := slices.IndexFunc(m.images, func(x storage.Snapshot) bool { return len(x.Image.Receipts) > 0 })
	for what, edit := range map[string]func([]storage.Snapshot) []storage.Snapshot{
		"none":             func([]storage.Snapshot) []storage.Snapshot { return nil },
		"one volume":       func(x []storage.Snapshot) []storage.Snapshot { return x[:1] },
		"one volume twice": func(x []storage.Snapshot) []storage.Snapshot { return []storage.Snapshot{x[0], x[0]} },
		"at the successor's epoch": func(x []storage.Snapshot) []storage.Snapshot {
			return atAuthority(x, in.Evidence.Successor)
		},
		"at the first authority's epoch": func(x []storage.Snapshot) []storage.Snapshot {
			return atAuthority(x, in.Evidence.Predecessors[0])
		},
		"one slot less": func(x []storage.Snapshot) []storage.Snapshot {
			r := x[used].Image.Receipts
			x[used].Image.Receipts, x[used].Image.Position.Sequence = r[:len(r)-1], x[used].Image.Position.Sequence-1
			return x
		},
		"a slot number more": func(x []storage.Snapshot) []storage.Snapshot { x[0].Image.Position.Sequence++; return x },
		"another receipt": func(x []storage.Snapshot) []storage.Snapshot {
			x[used].Image.Receipts = slices.Clone(x[used].Image.Receipts)
			x[used].Image.Receipts[0].SHA256[0] ^= 1
			return x
		},
		"another byte of a file": func(x []storage.Snapshot) []storage.Snapshot {
			for i := range x {
				for j := range x[i].Data {
					if len(x[i].Data[j]) > 0 {
						x[i].Data = slices.Clone(x[i].Data)
						x[i].Data[j] = slices.Clone(x[i].Data[j])
						x[i].Data[j][0] ^= 1
						return x
					}
				}
			}
			t.Fatal("no data")
			return nil
		},
	} {
		if _, err := RecoverTransactions(t.Context(), behindStart(t, in, 1, m.start, edit(slices.Clone(m.images)))); err == nil {
			t.Errorf("images: %s: taken", what)
		}
	}
	forged := *m.start
	forged.Checkpoint.Mixed.Version, forged.Checkpoint.Mixed.Inside = 2, nil
	_, err := RecoverTransactions(t.Context(), behindStart(t, in, 1, &forged, m.images))
	stale("a start inside that says it is one at an end", err)
	_, err = m.x.StartInside(forged.Checkpoint)
	stale("a start at an end from a prefix", err)
	// What the removed case of TestServiceStartsAtACheckpoint had: a start at an end that says
	// that it is one inside.
	forged = *m.start
	forged.Checkpoint.Mixed.Inside = &record.MixedInside{}
	_, err = RecoverTransactions(t.Context(), behindStart(t, in, 1, &forged, m.images))
	stale("a start inside with nothing of its authority", err)
	// Another authority than the one it is inside of.
	for what, edit := range map[string]func(*TransactionRecovery){
		"without the first authority": func(x *TransactionRecovery) { x.Evidence.Predecessors = x.Evidence.Predecessors[1:] },
		"without its own authority":   func(x *TransactionRecovery) { x.Evidence.Predecessors = x.Evidence.Predecessors[:1] },
	} {
		x := in
		x.Evidence.Start, x.Images = m.start, m.images
		edit(&x)
		_, err := RecoverTransactions(t.Context(), x)
		stale(what, err)
	}
}

// A prefix of a second authority that is asked for as if it were the first: its own baseline and
// images, and no word of the authority before. The start of it must not come out, or not be taken.
func TestReview6bImagesOfALineageThatWasCutShort(t *testing.T) {
	in, v := review6bTwoLives(t)
	ran := whileItRan(t, in, v)
	before := ran // as the takeover had it
	before.Retain = func(context.Context, []origintxn.Equivalent) error { return nil }
	before.Evidence.Journals = slices.Clone(before.Evidence.Journals)
	for i, j := range before.Evidence.Journals {
		before.Evidence.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			return err != nil || ref.Stream.Epoch == v.Authority.Volumes[0].Epoch
		})
	}
	h, err := RecoverTransactions(t.Context(), before)
	if err != nil {
		t.Fatal(err)
	}
	short := ran
	short.Evidence.Predecessors, short.Evidence.Baseline, short.Images = nil, h.Baseline(), h.Images()
	short.Evidence.Witnesses, short.Evidence.Equivalents = nil, nil
	short.Evidence.Journals = slices.Clone(short.Evidence.Journals)
	for i, j := range short.Evidence.Journals {
		short.Evidence.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			return err != nil || ref.Stream.Epoch != v.Authority.Volumes[0].Epoch
		})
	}
	tally := map[string]int{}
	for k := uint64(1); k <= v.Cut.Slot.Serial; k++ {
		p, _ := placeOf(t, v, k)
		x, err := RecoverTransactionPrefix(t.Context(), short, p)
		if err != nil {
			tally[fmt.Sprintf("refused: %.160v", err)]++
			continue
		}
		s, images, err := startInside(t, short, v, p)
		if err != nil {
			tally["no start"]++
			continue
		}
		tally[fmt.Sprintf("a start, %d requests known", len(x.recovered.Transactions()))]++
		if _, err := RecoverTransactions(t.Context(), behindStart(t, in, 1, s, images)); err == nil {
			t.Errorf("slot %d: a recovery that knows both authorities took the start", k)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(tally)) {
		t.Logf("%s: %d", name, tally[name])
	}
}
