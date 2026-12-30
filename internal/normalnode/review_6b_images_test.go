package normalnode

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	mixed "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Independent review of the images of a start inside an authority (r15 slice 6b), over the disks
// of real nodes with ordinary writes of every carried kind.

// review6bSerial is the slot that a frame is of, zero for none.
func review6bSerial(t *testing.T, raw []byte) uint64 {
	t.Helper()
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	switch p := r.Payload.(type) {
	case record.OriginFragment:
		return review6bSerial(t, p.GrantBytes)
	case record.OriginChoice:
		return p.Slot.Serial
	case record.SlotSelection:
		return p.Slot.Serial
	case record.NormalResult:
		return p.Selected.Slot.Serial
	case record.MemoryAcceptance:
		return p.Slot.Serial
	case record.NormalGrant:
		return p.Slot.Serial
	}
	if g, ok := record.PhaseGrant(r.Payload); ok {
		return g.Slot.Serial
	}
	return 0
}

func review6bRef(t *testing.T, raw []byte) record.NormalRef {
	t.Helper()
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func review6bHash(t *testing.T, a record.NormalAuthority) record.Hash {
	t.Helper()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// review6bRan is in as predecessor at had it while it ran, and the view of its journals up to
// slot k. ok is false if a stream has a frame of a later slot before one of slot k, or if A
// selected no slot k.
func review6bRan(t *testing.T, in fsservice.TransactionRecovery, at int, k uint64) (fsservice.TransactionRecovery, mixed.View, origintxn.Prefix, bool) {
	t.Helper()
	e := &in.Evidence
	a := e.Predecessors[at]
	hash, epoch := review6bHash(t, a), a.Volumes[0].Epoch
	e.Predecessors, e.Successor = e.Predecessors[:at], a
	var later []record.Hash
	for _, x := range e.Predecessors {
		later = append(later, review6bHash(t, x))
	}
	e.Witnesses = slices.DeleteFunc(slices.Clone(e.Witnesses), func(w origintxn.Witness) bool { return !slices.Contains(later, w.Authority) })
	e.Equivalents = slices.DeleteFunc(slices.Clone(e.Equivalents), func(x origintxn.Equivalent) bool { return !slices.Contains(later, x.Authority) })
	e.Journals = slices.Clone(e.Journals)
	v, p, found := mixed.View{Authority: a}, origintxn.Prefix{}, false
	for i, j := range e.Journals {
		e.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool { return review6bRef(t, raw).Stream.Epoch > epoch })
		streams := map[record.OriginStream]*mixed.Stream{}
		over := map[record.OriginStream]bool{}
		for _, raw := range e.Journals[i].Frames {
			ref := review6bRef(t, raw)
			if ref.Stream.Epoch != epoch {
				continue
			}
			s := streams[ref.Stream]
			if s == nil {
				s = &mixed.Stream{Stream: ref.Stream, Anchor: 1}
				streams[ref.Stream] = s
			}
			if over[ref.Stream] = over[ref.Stream] || review6bSerial(t, raw) > k; over[ref.Stream] {
				continue
			}
			s.Frames = append(s.Frames, raw)
			r, _ := record.DecodeNormal(raw)
			if c, ok := r.Payload.(record.SlotSelection); ok && c.Slot.Serial == k && c.Slot.Authority == hash {
				v.Cut, found = record.SelectedRef{Slot: c.Slot, Certificate: ref}, true
			}
		}
		for _, s := range streams {
			v.Streams = append(v.Streams, *s)
			cut := record.SourceCut{Stream: s.Stream, Anchor: 1}
			if n := len(s.Frames); n > 0 {
				ref := review6bRef(t, s.Frames[n-1])
				cut.Through, cut.Last = ref.Sequence, &ref
			}
			p.Sources = append(p.Sources, cut)
		}
	}
	p.Cut = v.Cut
	return in, v, p, found
}

// review6bBehind is in from the start s inside predecessor at, with nothing left below.
func review6bBehind(t *testing.T, in fsservice.TransactionRecovery, at int, s *origintxn.Start, images []storage.Snapshot) fsservice.TransactionRecovery {
	t.Helper()
	cuts := map[record.OriginStream]uint64{}
	for _, c := range s.Checkpoint.Manifest.Sources {
		cuts[c.Stream] = c.Through
	}
	e, first := &in.Evidence, in.Evidence.Predecessors[at].Volumes[0].Epoch
	below := func(ref record.NormalRef) bool {
		return ref.Stream.Epoch < first || ref.Sequence < cuts[ref.Stream]
	}
	rest := func(frames [][]byte) [][]byte {
		return slices.DeleteFunc(slices.Clone(frames), func(raw []byte) bool { return below(review6bRef(t, raw)) })
	}
	var gone []record.Hash
	for _, a := range e.Predecessors[:at] {
		gone = append(gone, review6bHash(t, a))
	}
	e.Start, in.Images = s, images
	e.Journals = slices.Clone(e.Journals)
	for i := range e.Journals {
		e.Journals[i].Frames = rest(e.Journals[i].Frames)
	}
	e.Equivalents = slices.DeleteFunc(slices.Clone(e.Equivalents), func(x origintxn.Equivalent) bool { return slices.Contains(gone, x.Authority) })
	for i := range e.Equivalents {
		if e.Equivalents[i].EndsAt == nil {
			e.Equivalents[i].Frames = rest(e.Equivalents[i].Frames)
		}
	}
	e.Witnesses = slices.DeleteFunc(slices.Clone(e.Witnesses), func(x origintxn.Witness) bool { return slices.Contains(gone, x.Authority) })
	for i, w := range e.Witnesses {
		w.Ledger, w.Disk.Ends = rest(w.Ledger), slices.Clone(w.Disk.Ends)
		for k := range w.Disk.Ends {
			w.Disk.Ends[k].Frames = maps.Clone(w.Disk.Ends[k].Frames)
			maps.DeleteFunc(w.Disk.Ends[k].Frames, func(_ uint64, ref record.NormalRef) bool { return below(ref) })
		}
		e.Witnesses[i] = w
	}
	return in
}

func review6bOther(got, want *fsservice.TransactionHistory) string {
	bare := func(h *fsservice.TransactionHistory) (storage.Image, []fsapi.UUID) {
		x := storage.CopyImage(h.Images()[0].Image)
		var ids []fsapi.UUID
		for _, r := range x.Receipts {
			ids = append(ids, r.ID)
		}
		x.Receipts = nil
		return x, ids
	}
	a, idsA := bare(got)
	b, idsB := bare(want)
	switch {
	case !reflect.DeepEqual(a, b) || !reflect.DeepEqual(got.Images()[0].Data, want.Images()[0].Data):
		return fmt.Sprintf("other files: %+v, want %+v", a, b)
	case !slices.Equal(idsA, idsB):
		return "receipts of other operations"
	case got.Baseline() != want.Baseline() || got.Generation() != want.Generation():
		return fmt.Sprintf("another baseline or generation: %d, want %d", got.Generation(), want.Generation())
	}
	return ""
}

// One ordinary write out of those that the wire carries, of C or of A itself, over a few names.
func (w *powerWorld) review6bWrite(rng *rand.Rand, n int, files map[string]fsapi.ObjectID) string {
	w.t.Helper()
	role := []int{roleA, roleC}[rng.IntN(2)]
	names := slices.Sorted(maps.Keys(files))
	key := fmt.Sprintf("w%d", n)
	if len(names) < 2 || rng.IntN(4) == 0 {
		w.reviewLaterAsk(role, key, reviewLaterCreate(key))
		if w.shows(key) {
			files[key] = w.reviewLaterObject(key)
		}
		return "create"
	}
	name := names[rng.IntN(len(names))]
	object := files[name]
	switch rng.IntN(5) {
	case 0:
		w.review6bThrough(role, key, fsapi.Command{Operation: fsapi.Write, Object: object, Offset: int64(rng.IntN(3)), Data: []byte(key)})
		return "write"
	case 1:
		w.reviewLaterAsk(role, key, fsapi.Command{Operation: fsapi.Truncate, Object: object, Size: int64(rng.IntN(6))})
		return "truncate"
	case 2:
		w.reviewLaterAsk(role, key, reviewLaterMode(object, uint16(0o600+rng.IntN(64)))) //nolint:gosec // small
		return "mode"
	case 3:
		w.reviewLaterAsk(role, key, fsapi.Command{Operation: fsapi.SymlinkOp, Name: key, Data: []byte(name)})
		return "symlink"
	}
	w.review6bUnlink(role, key, name, object)
	if !w.dark() && !w.shows(name) {
		delete(files, name)
		return "unlink"
	}
	return "no unlink"
}

// review6bThrough is a write through a handle that A opens for it and never closes, so an unlink
// may find the file open, and so may the end of the authority.
func (w *powerWorld) review6bThrough(role int, key string, c fsapi.Command) {
	w.t.Helper()
	o, err := w.closure().view.Begin(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	opened, err := w.closure().planner.Observe(w.t.Context(), o, roleOwner, fsapi.Command{Operation: fsapi.Open, Mount: c.Object.Home, Object: c.Object, Flags: fsapi.OpenFlags{Access: fsapi.WriteOnly}})
	if err := o.Close(); err != nil {
		w.t.Fatal(err)
	}
	if err != nil {
		w.t.Logf("open: %v", err) // its mode, or no such file any more
		return
	}
	q, p := w.net.b.claim(role, key)
	c.Mount = p.Command.Mount
	intent, err := intentOf(c, c.Object, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	c.Generation, c.Handle = opened.Generation, opened.Handle
	p.Command, p.Allocation = c, fsapi.ObjectID{}
	w.review6bSend(role, q, p, intent)
}

func (w *powerWorld) review6bUnlink(role int, key, name string, object fsapi.ObjectID) {
	w.t.Helper()
	q, p := w.net.b.claim(role, key)
	c := fsapi.Command{Operation: fsapi.Unlink, Mount: p.Command.Mount, Parent: p.Command.Parent, Name: name}
	p.Command, p.Allocation = c, fsapi.ObjectID{}
	intent, err := intentOf(c, object, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	w.review6bSend(role, q, p, intent)
}

func (w *powerWorld) review6bSend(role int, q record.Request, p Planning, intent record.Intent) {
	w.t.Helper()
	q.Document.Internal.Intent = intent
	w.net.mu.Lock()
	w.net.plans[q.Operation] = p
	w.net.mu.Unlock()
	if role == roleA {
		w.a.handsOver.Store(true)
		if o, err := w.nodes[roleA].r.Origin(); err == nil {
			_, _ = o.Submit(w.t.Context(), q)
		}
	} else if err := w.net.send(roleC, roleA, q); err != nil {
		w.t.Logf("C's request: %v", err)
	}
	w.net.settle()
}

// Two authorities with creates, writes, truncates, modes, symlinks, unlinks and transactions of C
// and of A, the first of them ended by a power cut at a random sync. From a start at each
// slot that a prefix takes, made from the baseline or from an earlier start, with all below it
// gone or there, the recovery has the state of the full replay.
func TestReview6bImagesOfOrdinaryWritesOfEveryKind(t *testing.T) {
	tally := map[string]int{}
	for seed := range uint64(5) {
		rng := rand.New(rand.NewPCG(seed, 67)) //nolint:gosec // a seeded history
		w := newPowerWorld(t, 660+seed, vfs.Lose)
		look5cOn(w)
		files := map[string]fsapi.ObjectID{}
		n := 0
		if !w.begin() {
			t.Fatal("dark")
		}
		for life := range 2 {
			if life == 0 {
				w.power[roleA].mu.Lock()
				w.power[roleA].at = w.power[roleA].syncs + 60 + rng.IntN(80)
				w.power[roleA].mu.Unlock()
			}
			for i := 0; i < 9 && !w.dark(); i++ {
				if i == 2 {
					if w.work(life + 1) {
						tally["transaction"]++
					}
					continue
				}
				n++
				tally[w.review6bWrite(rng, n, files)]++
			}
			tally[fmt.Sprintf("life %d dark %t", life, w.dark())]++
			w.net.lose.set(nil)
			w.cut(true)
			look5cOn(w)
			if life == 0 && !w.begin() {
				t.Fatal("dark")
			}
			for name := range files {
				if life == 0 && !w.shows(name) {
					delete(files, name)
				}
			}
		}
		input := w.mixedInput()
		a := w.nodes[roleA].r.roles
		image, limits, _, err := a.captured(t.Context(), input.Predecessors[0])
		if err != nil {
			t.Fatal(err)
		}
		in := fsservice.TransactionRecovery{Evidence: input, Images: []storage.Snapshot{image}, Limits: limits, MaxBytes: a.cfg.Limits.WithDefaults().MaxSnapshotBytes,
			Retain: func(context.Context, []origintxn.Equivalent) error { return nil }}
		want, err := fsservice.RecoverTransactions(t.Context(), in)
		if err != nil {
			t.Fatalf("seed %d: the full replay: %v", seed, err)
		}
		for _, x := range slices.Concat(want.OwnWrites(), want.OthersWrites()) {
			if x.Commit {
				tally[fmt.Sprintf("in the history: %T", x.Mutation.Intent.Arguments)]++
			}
		}
		type start struct {
			s      *origintxn.Start
			images []storage.Snapshot
		}
		var first []start
		for at := range input.Predecessors {
			for k := uint64(1); ; k++ {
				ran, v, p, ok := review6bRan(t, in, at, k)
				if !ok {
					break
				}
				ran.Retain = nil
				if at == 1 && len(first) > 0 && rng.IntN(2) == 0 {
					s := first[rng.IntN(len(first))]
					ran = review6bBehind(t, ran, 0, s.s, s.images)
					tally["made from a start"]++
				}
				x, err := fsservice.RecoverTransactionPrefix(t.Context(), ran, p)
				if err != nil {
					text := err.Error()
					tally["refused: "+text[strings.LastIndex(text, ": ")+2:min(len(text), strings.LastIndex(text, ": ")+34)]]++
					continue
				}
				facts, err := x.StartFacts()
				if err != nil {
					t.Fatal(err)
				}
				cp, err := mixed.CaptureMixed(v, mixed.Meta{Checkpoint: record.UUID{1},
					Baseline: record.ArtifactRef{Name: "baseline", Length: 1, SHA256: record.Hash{0xb0}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{0xb1}},
					Catalog:  record.Hash{0xc0}, Payload: record.Hash{0xd0}, Ledgers: record.Hash{0xe0}}, facts)
				if err != nil && strings.Contains(err.Error(), "needs a phase slot") {
					tally["no transaction yet"]++
					continue
				} else if err != nil {
					t.Fatalf("seed %d, authority %d, slot %d: the capture: %v", seed, at, k, err)
				}
				s, err := x.StartInside(cp)
				if err != nil {
					t.Fatalf("seed %d, authority %d, slot %d: %v", seed, at, k, err)
				}
				if at == 0 {
					first = append(first, start{s, x.Images()})
				}
				whole := in
				whole.Evidence.Start, whole.Images = s, x.Images()
				for what, from := range map[string]fsservice.TransactionRecovery{"all there": whole, "all gone": review6bBehind(t, in, at, s, x.Images())} {
					got, err := fsservice.RecoverTransactions(t.Context(), from)
					if err != nil {
						t.Fatalf("seed %d, authority %d, slot %d, %s: %v", seed, at, k, what, err)
					}
					if diff := review6bOther(got, want); diff != "" {
						t.Fatalf("seed %d, authority %d, slot %d, %s: %s", seed, at, k, what, diff)
					}
					tally[fmt.Sprintf("compared under authority %d", at)]++
				}
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(tally)) {
		t.Logf("%s: %d", name, tally[name])
	}
	if tally["unlink"] == 0 || tally["compared under authority 0"] < 20 || tally["compared under authority 1"] < 20 {
		t.Fatal("too little was compared")
	}
}
