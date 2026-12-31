package origintxn

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Independent review of r15 slice 5f.

// review5fSteps are the steps of one history: transactions, a floor, and the end of the session.
var review5fSteps = []func(*testing.T, *world){
	func(_ *testing.T, w *world) { w.submit(w.lw, 1) },
	func(_ *testing.T, w *world) { w.submit(w.la, 2) },
	func(t *testing.T, w *world) {
		if err := w.retire(w.lw, 1); err != nil {
			t.Fatal(err)
		}
	},
	func(_ *testing.T, w *world) { w.submit(w.lw, 3) },
	func(t *testing.T, w *world) {
		if err := w.retire(w.la, 3); err != nil {
			t.Fatal(err)
		}
	},
	func(t *testing.T, w *world) {
		if err := w.closeSession(w.lw); err != nil {
			t.Fatal(err)
		}
	},
}

func review5fWorld(t *testing.T, steps int) *world {
	t.Helper()
	w, _ := orderedWorld(t)
	w.ready(w.lw)
	w.settle()
	for _, f := range review5fSteps[:steps] {
		f(t, w)
		w.settle()
	}
	return w
}

func review5fAt(t *testing.T, steps int) (record.MixedClosureCheckpoint, *Recovered) {
	t.Helper()
	w := review5fWorld(t, steps)
	v := mixedView(t, w)
	r, _ := mixedRecover(t, w)
	c, err := closure.CaptureMixed(v, mixedMeta(), r.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatal(err)
	}
	return c, r
}

func sorted[T any](s []T) {
	slices.SortFunc(s, func(a, b T) int { return cmp.Compare(fmt.Sprintf("%+v", a), fmt.Sprintf("%+v", b)) })
}

// A floor and the end of the session come behind K: they are not in the facts at K, facts that
// have them are refused, and the state of the recovery is, field by field, that of one without a
// checkpoint, also in what only a later start reads.
func TestReview5fFloorsAndTheEndOfASessionBehindTheCheckpoint(t *testing.T) {
	whole, in := mixedRecover(t, review5fWorld(t, len(review5fSteps)))
	in.CheckpointInside = true
	var cuts []record.MixedClosureCheckpoint
	for n := range len(review5fSteps) + 1 {
		c, early := review5fAt(t, n)
		cuts = append(cuts, c)
		in.Checkpoint = &c
		got, err := Recover(in)
		if err != nil {
			t.Fatalf("behind step %d: %v", n, err)
		}
		if k := got.checkpointEffects; k != len(early.Effects()) || !reflect.DeepEqual(got.Effects()[:k], early.Effects()) {
			t.Fatalf("behind step %d: %d effects", n, k)
		}
		got.checkpointEffects, got.checkpointAt = 0, 0
		for _, r := range []*Recovered{got, whole} { // the evidence of the last authority is a set: it has no order
			sorted(r.last.in.Origins)
			sorted(r.last.in.Choices)
			sorted(r.last.in.Adoptions)
			sorted(r.last.in.Grants)
			sorted(r.last.in.Selections)
			sorted(r.last.in.Sources)
			sorted(r.last.in.Reports)
		}
		if !reflect.DeepEqual(got, whole) {
			t.Fatalf("behind step %d: the recovery is another one", n)
		}
	}
	for i, a := range cuts {
		for j, b := range cuts {
			if i == j {
				continue
			}
			x := a
			x.Mixed = b.Mixed
			x.Mixed.Place = a.Manifest.Cut
			in.Checkpoint = &x
			if _, err := Recover(in); err == nil {
				t.Errorf("slot %d with the facts behind step %d is proven", a.Manifest.Cut.Slot.Serial, j)
			}
			// all but the history digest and the serials are those of the later place
			x.Mixed.History, x.Mixed.Highest = a.Mixed.History, a.Mixed.Highest
			if _, err := Recover(in); err == nil {
				t.Errorf("slot %d with the sessions and answers behind step %d is proven", a.Manifest.Cut.Slot.Serial, j)
			}
		}
	}
}

// review5fLeaves calls do for each scalar in v, with a way to change it.
func review5fLeaves(path string, v reflect.Value, do func(path string, change func() (undo func()))) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			review5fLeaves(path, v.Elem(), do)
			do(path+"=nil", func() func() {
				old := reflect.ValueOf(v.Interface())
				v.Set(reflect.Zero(v.Type()))
				return func() { v.Set(old) }
			})
		}
	case reflect.Struct:
		for i := range v.NumField() {
			review5fLeaves(path+"."+v.Type().Field(i).Name, v.Field(i), do)
		}
	case reflect.Slice:
		for i := range v.Len() {
			review5fLeaves(fmt.Sprintf("%s[]", path), v.Index(i), do)
		}
		if v.Len() > 0 {
			do(path+"-last", func() func() {
				old := reflect.ValueOf(v.Interface())
				v.Set(v.Slice(0, v.Len()-1))
				return func() { v.Set(old) }
			})
		}
	case reflect.Array:
		do(path, func() func() {
			b := v.Index(v.Len() - 1)
			b.SetUint(b.Uint() ^ 1)
			return func() { b.SetUint(b.Uint() ^ 1) }
		})
	case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		for _, by := range []uint64{1, ^uint64(0)} {
			do(path, func() func() {
				old := v.Uint()
				v.SetUint(old + by)
				return func() { v.SetUint(old) }
			})
		}
	}
}

// Every scalar of the checkpoint is changed alone. What the proof inside an authority still
// takes must be exactly what the proof at its end takes too.
func TestReview5fEveryFieldOfTheCheckpoint(t *testing.T) {
	taken := func(c record.MixedClosureCheckpoint, in RecoverInput) (out []string) {
		raw, err := record.EncodeMixedClosureCheckpoint(c)
		if err != nil {
			t.Fatal(err)
		}
		if c, err = record.DecodeMixedClosureCheckpoint(raw); err != nil { // nothing shared
			t.Fatal(err)
		}
		in.Checkpoint, in.CheckpointInside = &c, true
		n := 0
		review5fLeaves("", reflect.ValueOf(&c).Elem(), func(path string, change func() func()) {
			n++
			undo := change()
			if _, err := Recover(in); err == nil && !slices.Contains(out, path) {
				out = append(out, path)
			}
			undo()
		})
		if _, err := Recover(in); err != nil {
			t.Fatal(err)
		}
		t.Logf("%d changes, taken: %v", n, out)
		return out
	}
	// behind the first transaction and the floor, and at the end
	_, in := mixedRecover(t, review5fWorld(t, 4))
	c, _ := review5fAt(t, 3)
	inside := taken(c, in)
	_, in = mixedRecover(t, review5fWorld(t, 3))
	atEnd := taken(c, in)
	if !slices.Equal(inside, atEnd) {
		t.Errorf("inside: %v\nat the end: %v", inside, atEnd)
	}
}

// Archives of a checkpoint inside an authority: a prefix is replayed as without one, and neither a
// listed archive nor a requested end may lie behind the source cut, though the sealed journal
// goes on there.
func TestReview5fArchivesOfACheckpointInside(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	r, _ := mixedRecover(t, w)
	w = mixedWorld(t)
	w.submit(w.lw, 2)
	w.settle()
	later := mixedView(t, w)
	whole, in := mixedRecover(t, w)
	in.CheckpointInside = true
	for i, s := range v.Streams {
		if len(s.Frames) < 5 || len(later.Streams[i].Frames) <= len(s.Frames) {
			continue
		}
		s.Frames = slices.Clone(s.Frames[:5])
		one, two := reviewArchivePair(t, v, s)
		in.Checkpoint = reviewArchiveCapture(t, v, r, one.ref, two.ref)
		in.Archives = map[record.ArtifactRef][]byte{one.ref.Artifact: one.data, two.ref.Artifact: two.data}
		in.ArchiveThrough = map[record.OriginStream]uint64{s.Stream: two.ref.Last}
		got, err := Recover(in)
		if err != nil || got.Baseline() != whole.Baseline() {
			t.Fatalf("archived prefix: %v", err)
		}
		long := *in.Checkpoint
		long.Manifest.Sources = slices.Clone(long.Manifest.Sources)
		for k := range long.Manifest.Sources { // the cut ends before the second archive does
			if x := &long.Manifest.Sources[k]; x.Stream == s.Stream {
				last, err := record.NormalReference(s.Frames[two.ref.Last-2])
				if err != nil {
					t.Fatal(err)
				}
				x.Through, x.Last = two.ref.Last-1, &last
			}
		}
		in.Checkpoint = &long
		if _, err := Recover(in); err == nil {
			t.Fatal("an archive behind the source cut is taken")
		}
		in.Checkpoint = reviewArchiveCapture(t, v, r, one.ref, two.ref)
		in.ArchiveThrough = map[record.OriginStream]uint64{s.Stream: uint64(len(v.Streams[i].Frames)) + 1}
		if _, err := Recover(in); err == nil {
			t.Fatal("a requested end behind the source cut is taken")
		}
		return
	}
	t.Fatal("no stream for it")
}
