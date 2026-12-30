package sequencer_test

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// Review of the next checkpoint in the same authority behind a start inside of it (r15 slice 6b;
// docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 10).

// review6bNextEvery is a stride of n with -short, and otherwise none.
func review6bNextEvery(n int) int {
	if testing.Short() {
		return n
	}
	return 1
}

// review6bNextWorld is one authority with all that a session and a transaction can leave before and
// behind a start: floors, sessions opened and closed, commits, a rejected request, declines, writes.
func review6bNextWorld(t *testing.T, see func(w *crashWorld, in origintxn.RecoverInput)) {
	t.Helper()
	w := review5fWorld(t, review5fFirst)
	o := w.nodes[inO1]
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		w.settle()
	}
	others := []record.UUID{uid(101), uid(102), uid(103)}
	for i, nonce := range others {
		id := w.session
		id.Nonce = nonce
		must(w.seq.OpenSession(o.launch, w.op(o), id, record.Credentials{UID: 1000, GID: 1000}))
		if i == 0 {
			must(w.seq.CloseSession(o.launch, w.op(o), id))
		}
	}
	w.rename(o, 2)
	w.settle()
	must(w.seq.RetireSession(o.launch, w.op(o), w.session, 1))
	w.write(w.nodes[inO2])
	w.settle()
	w.rename(w.nodes[inO2], 3)
	w.settle()
	// Half of it is over: a start in the middle has requests 2 and 3 answered and not retired.
	must(w.seq.RetireSession(o.launch, w.op(o), w.session, 2))
	w.reviewDecline(o)
	w.settle()
	w.rename(o, 4)
	w.settle()
	must(w.seq.RetireSession(o.launch, w.op(o), w.session, 4))
	id := w.session
	id.Nonce = others[1]
	must(w.seq.CloseSession(o.launch, w.op(o), id))
	id.Nonce = uid(104)
	must(w.seq.OpenSession(o.launch, w.op(o), id, record.Credentials{UID: 1000, GID: 1000}))
	w.write(o)
	w.settle()
	w.review5fEnds(inC, func(in origintxn.RecoverInput, _ *origintxn.Recovered) { see(w, in) })
}

// review6bForger writes the frames of one authority anew with a change in some of them: each frame
// that names a changed one names it as it is now, as an A would have written it that did so.
type review6bForger struct {
	t      *testing.T
	raw    map[record.NormalRef][]byte
	order  []record.NormalRef
	orders map[int][]record.NormalRef // of each journal
}

func review6bForge(t *testing.T, in origintxn.RecoverInput) *review6bForger {
	t.Helper()
	f := &review6bForger{t: t, raw: map[record.NormalRef][]byte{}, orders: map[int][]record.NormalRef{}}
	for i, j := range in.Journals {
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			f.raw[ref] = raw
			f.order, f.orders[i] = append(f.order, ref), append(f.orders[i], ref)
		}
	}
	return f
}

var review6bRefType = reflect.TypeFor[record.NormalRef]()

// review6bEach calls see with every value within v that can be set.
func review6bEach(v reflect.Value, path string, see func(string, reflect.Value) bool) {
	if v.CanSet() && !see(path, v) {
		return
	}
	switch v.Kind() { //nolint:exhaustive // the others have nothing within
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			review6bEach(v.Elem(), path, see)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			review6bEach(v.Field(i), path+"."+v.Type().Field(i).Name, see)
		}
	case reflect.Slice:
		for i := range v.Len() {
			review6bEach(v.Index(i), path+"[]", see)
		}
	}
}

// decoded is the frame ref with a payload that can be changed.
func (f *review6bForger) decoded(ref record.NormalRef) (record.NormalRecord, reflect.Value) {
	f.t.Helper()
	r, err := record.DecodeNormal(f.raw[ref])
	if err != nil {
		f.t.Fatal(err)
	}
	p := reflect.New(reflect.TypeOf(r.Payload))
	p.Elem().Set(reflect.ValueOf(r.Payload))
	return r, p
}

// written is in with the edits done, each on the frame that it is named by.
func (f *review6bForger) written(in origintxn.RecoverInput, edits map[record.NormalRef]func(*record.NormalRecord, reflect.Value)) (origintxn.RecoverInput, error) {
	f.t.Helper()
	now, busy := map[record.NormalRef][]byte{}, map[record.NormalRef]bool{}
	var write func(ref record.NormalRef) (record.NormalRef, []byte, error)
	write = func(ref record.NormalRef) (record.NormalRef, []byte, error) {
		if raw, ok := now[ref]; ok {
			out, err := record.NormalReference(raw)
			return out, raw, err
		}
		if f.raw[ref] == nil || busy[ref] {
			return ref, nil, nil // of another authority, or of itself
		}
		busy[ref] = true
		r, p := f.decoded(ref)
		if edit := edits[ref]; edit != nil {
			edit(&r, p)
		}
		var failed error
		review6bEach(p, "", func(_ string, v reflect.Value) bool {
			if v.Type() != review6bRefType {
				return true
			}
			out, _, err := write(v.Interface().(record.NormalRef))
			if err != nil {
				failed = err
			}
			v.Set(reflect.ValueOf(out))
			return false
		})
		if failed != nil {
			return ref, nil, failed
		}
		if x, ok := p.Interface().(*record.OriginFragment); ok {
			grant, err := record.NormalReference(x.GrantBytes)
			if err != nil {
				return ref, nil, err
			}
			if _, raw, err := write(grant); err != nil {
				return ref, nil, err
			} else if raw != nil {
				x.GrantBytes = raw
			}
		}
		review6bSort(p)
		r.Payload = p.Elem().Interface()
		raw, err := record.EncodeNormal(r)
		if err != nil {
			return ref, nil, err
		}
		now[ref] = raw
		out, err := record.NormalReference(raw)
		return out, raw, err
	}
	in.Journals = slices.Clone(in.Journals)
	for i := range in.Journals {
		in.Journals[i].Frames = nil
		for _, ref := range f.orders[i] {
			_, raw, err := write(ref)
			if err != nil {
				return in, err
			}
			in.Journals[i].Frames = append(in.Journals[i].Frames, raw)
		}
	}
	return in, nil
}

// review6bSort puts each list of references into the order that the codec asks for.
func review6bSort(p reflect.Value) {
	review6bEach(p, "", func(_ string, v reflect.Value) bool {
		if refs, ok := v.Interface().([]record.NormalRef); ok {
			slices.SortStableFunc(refs, review6bOrder)
			v.Set(reflect.ValueOf(slices.CompactFunc(refs, func(a, b record.NormalRef) bool { return review6bOrder(a, b) == 0 })))
		}
		return true
	})
}

// review6bView is the view of the authority that runs, from the journals of in.
func review6bView(t *testing.T, in origintxn.RecoverInput) closure.View {
	t.Helper()
	v := closure.View{Authority: in.Successor}
	for _, j := range in.Journals {
		for _, m := range in.Successor.Volumes {
			s := closure.Stream{Stream: streamUnder(in.Successor, j.Node, m.Volume), Anchor: 1}
			for _, raw := range j.Frames {
				if ref, err := record.NormalReference(raw); err != nil {
					t.Fatal(err)
				} else if ref.Stream == s.Stream {
					s.Frames = append(s.Frames, raw)
				}
			}
			v.Streams = append(v.Streams, s)
		}
	}
	return v
}

// review6bWhole is the start at p that is made from the baseline, over the journals of running.
func review6bWhole(t *testing.T, running origintxn.RecoverInput, p origintxn.Prefix) (*origintxn.Start, error) {
	t.Helper()
	r, err := origintxn.RecoverPrefix(running, p)
	if err != nil {
		return nil, err
	}
	facts, err := r.StartFacts(p.Cut, startImages)
	if err != nil {
		return nil, err
	}
	c, err := closure.CaptureMixed(viewBehind(review6bView(t, running), p), mixedMeta(), facts)
	if err != nil {
		return nil, fmt.Errorf("the capture: %w", err)
	}
	return r.StartInside(c)
}

// review6bOrder is the order of the codec for a set of references.
func review6bOrder(a, b record.NormalRef) int {
	key := func(r record.NormalRef) string {
		return fmt.Sprintf("%x %x %x %020d %020d", r.Stream.Volume, r.Stream.Origin, r.Stream.Journal, r.Stream.Epoch, r.Sequence)
	}
	return strings.Compare(key(a), key(b))
}

// review6bAt is review6aPlace for the authority that runs in running.
func review6bAt(t *testing.T, running origintxn.RecoverInput, k uint64) (origintxn.Prefix, bool) {
	t.Helper()
	running.Predecessors = append(slices.Clone(running.Predecessors), running.Successor)
	return review6aPlace(t, running, len(running.Predecessors)-1, k)
}

// review6bChanges are the values that a leaf of a frame may get instead of its own.
func review6bChanges(v reflect.Value, refs map[uint16][]record.NormalRef, ids []record.UUID) (out []reflect.Value) {
	add := func(x any) { out = append(out, reflect.ValueOf(x).Convert(v.Type())) }
	switch x := v.Interface().(type) {
	case record.NormalRef:
		for _, other := range refs[x.Kind] {
			if other != x {
				add(other)
			}
		}
		x.SHA256[0] ^= 1 // a frame that there never was
		add(x)
		return out
	case record.UUID:
		for _, id := range ids {
			if id != x {
				add(id)
			}
		}
		x[0] ^= 1
		add(x)
		return out
	case record.Hash:
		x[0] ^= 1
		add(x)
		return out
	}
	switch v.Kind() { //nolint:exhaustive // the others have no value of their own
	case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		add(v.Uint() + 1)
		if v.Uint() > 0 {
			add(v.Uint() - 1)
		}
	case reflect.Pointer:
		if !v.IsNil() {
			out = append(out, reflect.Zero(v.Type()))
		}
	case reflect.Slice:
		if v.Len() > 0 {
			out = append(out, reflect.Zero(v.Type()), v.Slice(1, v.Len()))
		}
		if all, ok := v.Interface().([]record.NormalRef); ok {
			for _, other := range refs[record.TxnResultKind] {
				if !slices.Contains(all, other) {
					add(append(slices.Clone(all), other))
				}
			}
		}
	}
	return out
}

type review6bLeaf struct {
	path  string
	value reflect.Value
}

// review6bLeaves are the values of a payload, but not the authority and the bytes that it carries.
func review6bLeaves(p reflect.Value) (out []review6bLeaf) {
	review6bEach(p.Elem(), "", func(path string, v reflect.Value) bool {
		switch v.Interface().(type) {
		case record.NormalAuthority, []byte:
			return false
		case record.NormalRef, record.UUID, record.Hash:
			out = append(out, review6bLeaf{path, v})
			return false
		}
		out = append(out, review6bLeaf{path, v})
		return true
	})
	return out
}

// review6bNextOpen is what a checkpoint behind a start takes of an A that wrote it wrong, and the one from
// the baseline does not: the floor before a floor or a close, which
// copy of the affinity a bind names, and the request number of a write that was used below.
// Beside them any dependency on something below. The list may only shrink.
var review6bNextOpen = []string{"TxnFloor.Previous", "TxnBind.Affinity", "TxnSession.Previous", "NormalGrant.Document.Internal.ID.Number"}

// One value of one frame behind a start is another than A wrote, and every frame that names it is
// written to fit: the fault of an A, not of a disk. What the checkpoint from the baseline
// refuses then the one behind the start refuses as well, or it is one of the things that part 12,
// item 10 leaves open; and it never refuses alone. HFS_REVIEW_6B_NEXT is how many places of each
// kind are tried.
func TestReview6bNextAnotherValueInAFrame(t *testing.T) {
	most, err := strconv.Atoi(cmp.Or(os.Getenv("HFS_REVIEW_6B_NEXT"), "1"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var all sync.WaitGroup
	busy := make(chan struct{}, runtime.GOMAXPROCS(0))
	review6bNextWorld(t, func(w *crashWorld, in origintxn.RecoverInput) {
		running := runningEvidence(t, in, 0)
		f := review6bForge(t, running)
		kinds := review5fKinds(t, in, 0)
		at := func(k uint64) *origintxn.Start {
			p, _ := review6bAt(t, running, k)
			s, err := review6bWhole(t, running, p)
			if err != nil {
				t.Fatal(k, err)
			}
			return s
		}
		starts := []*origintxn.Start{at(46)}
		if !testing.Short() {
			starts = append(starts, at(20))
		}
		refs, ids := map[uint16][]record.NormalRef{}, []record.UUID{}
		slots := map[record.NormalRef]uint64{}
		for _, ref := range f.order {
			refs[ref.Kind] = append(refs[ref.Kind], ref)
			if slot, ok := review5fSlot(t, f.raw[ref]); ok {
				slots[ref] = slot.Serial
			}
		}
		for i, r := range refs { // the first, the last, and two between
			if n := len(r); n > 4 {
				refs[i] = []record.NormalRef{r[0], r[n/3], r[2*n/3], r[n-1]}
			}
		}
		turn, ends := 0, []uint64{32, 34, 46, 48, 60, 61, 62, 63, 64}
		seen, tally, missed, alone := map[string]int{}, map[string]int{}, map[string]string{}, map[string]string{}
		count := func(what string) {
			mu.Lock()
			defer mu.Unlock()
			tally[what]++
		}
		for _, ref := range f.order {
			k := slots[ref]
			for _, s := range starts {
				if k <= s.Checkpoint.Mixed.Place.Slot.Serial || k == 0 || kinds[k] == 0 {
					continue
				}
				_, p := f.decoded(ref)
				for n, leaf := range review6bLeaves(p) {
					v := leaf.value
					_, whole := v.Interface().(record.NormalRef)
					name := fmt.Sprintf("%s%s behind %d", strings.TrimPrefix(p.Type().String(), "*record."), leaf.path, s.Checkpoint.Mixed.Place.Slot.Serial)
					if seen[name]++; seen[name] > most {
						continue
					}
					for i, change := range review6bChanges(v, refs, ids) {
						if turn++; turn%review6bNextEvery(40) != 0 && !strings.HasPrefix(name, "TxnFloor") {
							continue
						}
						for _, sync := range []bool{false, true} {
							if sync && !whole {
								continue
							}
							edit := func(_ *record.NormalRecord, p reflect.Value) {
								review6bLeaves(p)[n].value.Set(change)
								if h := p.Elem().FieldByName("Header"); sync && h.IsValid() {
									deps := h.FieldByName("Dependencies").Addr().Interface().(*[]record.NormalRef)
									if i := slices.Index(*deps, v.Interface().(record.NormalRef)); i >= 0 {
										(*deps)[i] = change.Interface().(record.NormalRef)
									}
								}
							}
							busy <- struct{}{}
							all.Go(func() {
								defer func() { <-busy }()
								bad, err := f.written(running, map[record.NormalRef]func(*record.NormalRecord, reflect.Value){ref: edit})
								if err != nil {
									count("no frame")
									return
								}
								end := ends[slices.IndexFunc(ends, func(e uint64) bool { return e >= k })]
								place, ok := review6bAt(t, bad, end)
								if !ok {
									count("no place")
									return
								}
								next, _, errB := w.nextStart(review6bView(t, bad), bad, place, s)
								start, errW := review6bWhole(t, bad, place)
								what := fmt.Sprintf("%s, change %d (deps %v), slot %d", name, i, sync, k)
								mu.Lock()
								defer mu.Unlock()
								switch {
								case errB == nil && errW == nil:
									tally["both take it"]++
									if !sameFacts(t, start, next.Checkpoint.Mixed) {
										t.Errorf("%s: other facts", what)
									}
								case errB != nil && errW != nil:
									tally["both refuse"]++
								case errB == nil:
									tally["taken behind the start"]++
									missed[what] = errW.Error()
								default:
									tally["refused behind the start"]++
									alone[what] = errB.Error()
								}
							})
						}
					}
				}
			}
		}
		all.Wait()
		t.Logf("%v", tally)
		open := map[string]int{}
		for _, x := range slices.Sorted(maps.Keys(missed)) {
			path, _, _ := strings.Cut(x, " ")
			if open[path]++; open[path] == 1 {
				t.Logf("only from the baseline, %s: %s", x, missed[x])
			}
			if !strings.HasSuffix(path, "Dependencies") && !strings.HasSuffix(path, "Dependencies[]") && !slices.Contains(review6bNextOpen, path) {
				t.Errorf("only from the baseline, %s: %s", x, missed[x])
			}
		}
		t.Logf("%v", open)
		for _, x := range slices.Sorted(maps.Keys(alone)) {
			t.Errorf("refused behind the start alone, %s: %s", x, alone[x])
		}
	})
}

// One fact of a start is wrong and its digest is written down all the same. The starts that are
// made from it, and a recovery behind the authority, take over what they cannot see: each link
// trusts the digest of the one before and nothing else.
func TestReview6bNextAMistakeInAStart(t *testing.T) {
	review6bNextWorld(t, func(w *crashWorld, in origintxn.RecoverInput) {
		running := runningEvidence(t, in, 0)
		view := w.view(running.Successor, record.SelectedRef{})
		places := []origintxn.Prefix{}
		for _, k := range []uint64{34, 48, 64} {
			p, _ := review6bAt(t, running, k)
			places = append(places, p)
		}
		first, _ := review6bAt(t, running, 20)
		start, err := review6bWhole(t, running, first)
		if err != nil {
			t.Fatal(err)
		}
		truth, err := origintxn.Recover(in)
		if err != nil {
			t.Fatal(err)
		}
		copied := func() record.MixedClosureCheckpoint {
			return storedStart(t, start.Checkpoint)
		}
		// through makes the starts behind s and then the recovery, and says who noticed.
		through := func(s *origintxn.Start) (string, error) {
			for i, p := range places {
				next, _, err := w.nextStart(view, running, p, s)
				if err != nil {
					return fmt.Sprintf("link %d", i+1), err
				}
				s = next
			}
			got, err := origintxn.Recover(w.trimmedTo(in, 0, s))
			if err != nil {
				return "the recovery", err
			}
			if diff := review6bDiffer(s, got, truth); diff != "" {
				return "NOBODY", fmt.Errorf("%.160s", diff)
			}
			return "nobody, and the history is right", nil
		}
		if who, err := through(start); err != nil {
			t.Fatal(who, err)
		}
		c := copied()
		out := map[string]map[string]int{}
		for n, leaf := range review6bLeaves(reflect.ValueOf(&c.Mixed)) {
			if n%review6bNextEvery(9) != 0 {
				continue
			}
			for _, change := range review6bChanges(leaf.value, map[uint16][]record.NormalRef{}, nil) {
				bad := copied()
				review6bLeaves(reflect.ValueOf(&bad.Mixed))[n].value.Set(change)
				// A mistake in the table is one in its name too: else the frame alone refuses it.
				if name, err := record.OperationsOf(bad.Mixed.Identities); err == nil && strings.HasPrefix(leaf.path, ".Identities") {
					bad.Mixed.Start.Operations = name
				}
				digest, err := record.MixedClosureCheckpointDigest(bad)
				who := "no checkpoint"
				if err == nil {
					who, err = through(&origintxn.Start{Checkpoint: bad, Digest: digest})
				}
				if out[who] == nil {
					out[who] = map[string]int{}
				}
				out[who][leaf.path]++
				if who == "NOBODY" && strings.HasPrefix(leaf.path, ".Inside") {
					t.Errorf("%s: %v", leaf.path, err)
				}
			}
		}
		for _, who := range slices.Sorted(maps.Keys(out)) {
			t.Logf("%s: %v", who, out[who])
		}
	})
}

// review6bRestarted is one authority under which O1 and then O2 start again, with new launches: each
// goes on in its journals, with transactions and writes of its own. Then a successor, in which O2 does.
func review6bRestarted(t *testing.T, see func(w *crashWorld, in origintxn.RecoverInput)) {
	t.Helper()
	w := review5fWorld(t, review5fFirst)
	again := func(at int) {
		t.Helper()
		n := w.nodes[at]
		w.crash(n)
		w.settle()
		n.boot()
		n.join()
		for _, x := range w.nodes {
			if x != n && x.launch != w.authority.OwnerPartner {
				if err := x.repl.ExpectIncarnation(n.launch); err != nil {
					t.Fatal(err)
				}
			}
		}
		w.connect(w.node(w.authority.Sequencer), n)
		w.settle()
	}
	work := func(at int, number uint64) {
		t.Helper()
		w.rename(w.nodes[at], number)
		w.settle()
		if !w.done(number) {
			t.Fatalf("request %d: %+v, %s", number, w.told[number], w.errs())
		}
		w.write(w.nodes[at])
		w.settle()
	}
	again(inO1)
	work(inO1, 2)
	again(inO2)
	work(inO2, 3)
	w.review5fEnds(inC, nil)
	w.settle()
	work(inO1, 4)
	again(inO2)
	work(inO2, 5)
	w.review5fEnds(inA, func(in origintxn.RecoverInput, _ *origintxn.Recovered) { see(w, in) })
}

// From a random earlier place, and in a chain of random steps, a later place is taken or refused as
// from the baseline, and gives the same facts: also in the first run of a successor, which repeats
// sessions, floors, closes and the affinity, and over nodes that started again under the authority.
func TestReview6bNextAnyTwoPlaces(t *testing.T) {
	tally := map[string]int{}
	pairs := func(name string, seed uint64) func(w *crashWorld, in origintxn.RecoverInput) {
		return func(_ *crashWorld, in origintxn.RecoverInput) {
			r := rand.New(rand.NewPCG(seed, 7)) //nolint:gosec // seeded
			for at := range in.Predecessors {
				running := runningEvidence(t, in, at)
				view := review6bView(t, running)
				w := &crashWorld{t: t}
				kinds := review5fKinds(t, in, at)
				var starts []*origintxn.Start
				var chain *origintxn.Start
				for k := uint64(1); kinds[k] != 0; k++ {
					p, ok := review6bAt(t, running, k)
					if !ok || kinds[k] > record.TxnClaimKind && kinds[k] != record.TxnResultKind && r.IntN(6) > 0 {
						continue // most places with an open transaction
					}
					if r.IntN(2) == 0 {
						var left int
						p, left = early(t, running, p) // the last acceptances come behind the cut
						tally["acceptances behind a cut"] += left
					}
					whole, errW := review6bWhole(t, running, p)
					var from []*origintxn.Start
					if len(starts) > 0 {
						from = append(from, starts[r.IntN(len(starts))], starts[0])
					}
					if chain != nil && r.IntN(3) == 0 {
						from = append(from, chain)
					}
					for i, s := range from {
						next, _, err := w.nextStart(view, running, p, s)
						switch {
						case err == nil && errW == nil:
							tally["taken"]++
							if !sameFacts(t, whole, next.Checkpoint.Mixed) {
								t.Errorf("%s, authority %d, slot %d behind %d: other facts", name, at, k, s.Checkpoint.Mixed.Place.Slot.Serial)
							}
							for _, x := range s.Checkpoint.Manifest.Sources {
								if n := slices.IndexFunc(p.Sources, func(y record.SourceCut) bool { return y.Stream == x.Stream }); x.Through == 0 && p.Sources[n].Through > 0 {
									tally["streams without a frame at the start"]++
								}
							}
							if i == 2 {
								chain = next
								tally["in a chain"]++
							}
						case err != nil && errW != nil:
							tally["refused"]++
						default:
							t.Errorf("%s, authority %d, slot %d (kind %d) behind %d: %v, from the baseline: %v", name, at, k, kinds[k], s.Checkpoint.Mixed.Place.Slot.Serial, err, errW)
						}
					}
					if errW == nil {
						starts = append(starts, whole)
						if chain == nil {
							chain = whole
						}
					} else {
						tally[fmt.Sprintf("from the baseline: %.90s", errW)]++
					}
				}
			}
		}
	}
	review6bRestarted(t, pairs("restarted", 1))
	for seed := uint64(60); seed < 64 && !testing.Short(); seed++ {
		review6aHistory(t, seed, 3, pairs(fmt.Sprintf("seed %d", seed), seed))
	}
	t.Logf("%v", tally)
	if tally["taken"] == 0 || tally["in a chain"] == 0 {
		t.Fatal("the histories do not show what the test is for")
	}
}

// The disk that the next start is made from has the frame at each cut and lost what comes behind, or
// has another frame there: written on after a lost end. The place is read from that very disk.
// It is refused, or the facts are the ones there were.
func TestReview6bNextADiskThatLostWhatIsBehindTheCut(t *testing.T) {
	review6bNextWorld(t, func(w *crashWorld, in origintxn.RecoverInput) {
		running := runningEvidence(t, in, 0)
		f := review6bForge(t, running)
		view := review6bView(t, running)
		place, _ := review6bAt(t, running, 48)
		first, _ := review6bAt(t, running, 32)
		s, err := review6bWhole(t, running, first)
		if err != nil {
			t.Fatal(err)
		}
		good, _, err := w.nextStart(view, running, place, s)
		if err != nil {
			t.Fatal(err)
		}
		tally := map[string]int{}
		try := func(what string, bad origintxn.RecoverInput, p origintxn.Prefix) {
			r, err := origintxn.RecoverPrefix(behindIt(t, bad, s), from(p, s))
			switch {
			case errors.Is(err, origintxn.ErrWaiting):
				tally[what+": waits"]++
			case errors.Is(err, origintxn.ErrContradiction):
				tally[what+": a contradiction"]++
			case err != nil:
				tally[what+": "+err.Error()]++
			default:
				facts, err := r.StartFacts(p.Cut, good.Checkpoint.Mixed.Start.Images)
				if err != nil {
					t.Fatal(err)
				}
				if reflect.DeepEqual(facts, good.Checkpoint.Mixed) {
					tally[what+": the same facts"]++
					return
				}
				// A result that was written again is evidence of an answer, and a floor may name the first.
				whole, errW := review6bWhole(t, bad, p)
				next, _, err := w.nextStart(review6bView(t, bad), bad, p, s)
				if (err == nil) != (errW == nil) || err == nil && !sameFacts(t, whole, next.Checkpoint.Mixed) {
					t.Errorf("%s: %v, from the baseline: %v, or other facts", what, err, errW)
				}
				if err != nil {
					tally[what+": the capture refuses"]++
					return
				}
				tally[what+": the facts of the baseline"]++
			}
		}
		for n, j := range running.Journals {
			for i, raw := range j.Frames {
				ref := f.orders[n][i]
				cut := place.Sources[slices.IndexFunc(place.Sources, func(x record.SourceCut) bool { return x.Stream == ref.Stream })]
				was := from(place, s).Sources[slices.IndexFunc(place.Sources, func(x record.SourceCut) bool { return x.Stream == ref.Stream })].Anchor
				if i%review6bNextEvery(17) != 0 || ref.Sequence > cut.Through || ref.Sequence < was || ref.Sequence == was && was > 1 {
					continue
				}
				bad := running
				bad.Journals = slices.Clone(running.Journals)
				bad.Journals[n].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
					x, _ := record.NormalReference(raw)
					return x.Stream == ref.Stream && x.Sequence >= ref.Sequence
				})
				try("lost, the place as it was", bad, place)
				if p, ok := review6bAt(t, bad, 48); ok {
					try("lost, the place of what is left", bad, p)
				}
				r, err := record.DecodeNormal(raw)
				if err != nil {
					t.Fatal(err)
				}
				r.Observed.Nanoseconds ^= 1
				other, err := record.EncodeNormal(r)
				if err != nil {
					t.Fatal(err)
				}
				bad.Journals[n].Frames = slices.Clone(j.Frames)
				bad.Journals[n].Frames[i] = other
				try(fmt.Sprintf("another frame of kind %d", ref.Kind), bad, place)
				if p, ok := review6bAt(t, bad, 48); ok {
					try(fmt.Sprintf("another frame of kind %d, its place", ref.Kind), bad, p)
				}
			}
		}
		for _, what := range slices.Sorted(maps.Keys(tally)) {
			t.Logf("%s: %d", what, tally[what])
		}
	})
}

// A slot behind the start has the operation of one below it. The answers table of A refuses a
// used one, so this is a fault of A. From the baseline the capture finds it, and behind the start
// for a write and a decline. The start does not say which sessions and floors this authority had
// already repeated, so one of those with a used operation is taken.
func TestReview6bNextAnOperationThatWasUsedBelow(t *testing.T) {
	review6bNextWorld(t, func(w *crashWorld, in origintxn.RecoverInput) {
		running := runningEvidence(t, in, 0)
		f := review6bForge(t, running)
		ops := map[uint64]record.UUID{}
		for _, ref := range f.order {
			if slot, ok := review5fSlot(t, f.raw[ref]); ok {
				r, _ := f.decoded(ref)
				ops[slot.Serial] = r.Operation
			}
		}
		p, _ := review6bAt(t, running, 46)
		s, err := review6bWhole(t, running, p)
		if err != nil {
			t.Fatal(err)
		}
		for name, c := range map[string][3]uint64{ // the slot, the one below it, the place
			"a write": {64, 4, 64}, "a floor": {61, 33, 61}, "a session": {63, 17, 63}, "a write as a floor": {61, 4, 61}, "a write as a decline": {48, 34, 48},
		} {
			edits := map[record.NormalRef]func(*record.NormalRecord, reflect.Value){}
			for _, ref := range f.order {
				edits[ref] = func(r *record.NormalRecord, p reflect.Value) {
					if r.Operation != ops[c[0]] {
						return
					}
					r.Operation = ops[c[1]]
					review6bEach(p, "", func(_ string, v reflect.Value) bool {
						if id, ok := v.Interface().(record.UUID); ok && id == ops[c[0]] {
							v.Set(reflect.ValueOf(ops[c[1]]))
						}
						return true
					})
				}
			}
			bad, err := f.written(running, edits)
			if err != nil {
				t.Fatal(name, err)
			}
			place, _ := review6bAt(t, bad, c[2])
			_, errR := origintxn.RecoverPrefix(bad, place)
			_, errW := review6bWhole(t, bad, place)
			next, _, err := w.nextStart(review6bView(t, bad), bad, place, s)
			if errR != nil || (errW == nil) != (name == "a write as a floor") {
				t.Errorf("%s: from the baseline: %v, %v", name, errR, errW)
			}
			if open := name == "a floor" || name == "a session"; (err == nil) != open || err != nil && !strings.Contains(err.Error(), "of below the start allocated another grant") {
				t.Errorf("%s, behind the start: %v", name, err)
			}
			t.Logf("%s: the prefix from the baseline: %v; the checkpoint from there: %v; behind the start: %v", name, errR, errW, err)
			if err == nil {
				t.Logf("   %d identities, the start has %d", len(next.Checkpoint.Mixed.Identities), len(s.Checkpoint.Mixed.Identities))
			}
		}
	})
}
