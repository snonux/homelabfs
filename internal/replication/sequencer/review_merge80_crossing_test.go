package sequencer_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// Review of the merge of PR 79 (the next checkpoint behind a start inside its authority) into
// PR 80 (a return above a floor): what one side writes goes through the check of the other.

// merge80Return is running with a return of the origin of the ordinary slot n behind that slot, or
// inside of it if open: then the next launch stages the grant and declines it.
type merge80Return struct {
	open, seal bool
	floor      uint64 // the place of the report's floor, 0 for none
}

func (x merge80Return) in(t *testing.T, running origintxn.RecoverInput, n uint64) origintxn.RecoverInput {
	t.Helper()
	encode := func(r record.NormalRecord) []byte {
		t.Helper()
		raw, err := record.EncodeNormal(r)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	f := review6bForge(t, running)
	var grant record.NormalGrant
	var grantRef, first, end record.NormalRef // the first and the last frame of the slot in its origin's stream
	for _, ref := range f.order {
		if slot, ok := review5fSlot(t, f.raw[ref]); !ok || slot.Serial != n {
			continue
		}
		r, _ := f.decoded(ref)
		switch p := r.Payload.(type) {
		case record.NormalGrant:
			grant, grantRef = p, ref
		case record.OriginFragment:
			first = ref
		case record.NormalResult:
			end = ref
		}
	}
	if grantRef.Sequence == 0 || first.Sequence == 0 || end.Sequence == 0 || first.Stream != end.Stream {
		t.Fatalf("slot %d is no whole ordinary write", n)
	}
	old := grant.OriginLaunch
	next := record.Launch{Node: old.Node, Incarnation: uid(0x7e)}
	at := end.Sequence + 1 // of the report
	sealAt := uint64(0)    // behind A's last frame
	if x.open {
		at, sealAt = first.Sequence, grantRef.Sequence+1
	}
	edits := map[record.NormalRef]func(*record.NormalRecord, reflect.Value){}
	for _, ref := range f.order {
		slot, named := review5fSlot(t, f.raw[ref])
		mine := x.open && named && slot.Serial == n
		later := ref.Stream == first.Stream && ref.Sequence >= at || x.seal && sealAt > 0 && ref.Stream == grantRef.Stream && ref.Sequence >= sealAt
		if !mine && !later {
			continue
		}
		edits[ref] = func(r *record.NormalRecord, p reflect.Value) {
			if later {
				r.Sequence++
			}
			if !mine {
				return
			}
			switch p := p.Interface().(type) {
			case *record.OriginFragment:
				r.Creator = next
			case *record.OriginChoice:
				r.Creator, p.Choice, p.Prepared = next, 2, nil
			case *record.NormalResult:
				r.Creator, p.Value = next, grant.NoEffectResult
			case *record.SlotSelection:
				p.Outcome = 2
			case *record.MemoryAcceptance:
				if p.Phase > 1 {
					p.DurableThrough++
				}
			}
		}
	}
	out, err := f.written(running, edits)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := record.NormalAuthorityHash(running.Successor)
	if err != nil {
		t.Fatal(err)
	}
	var report record.NormalRef
	insert := func(stream record.OriginStream, creator record.Launch, at uint64, make func(before []record.NormalRef) any) (ref record.NormalRef) {
		t.Helper()
		for i, j := range out.Journals {
			if j.Node != stream.Origin {
				continue
			}
			var before []record.NormalRef
			place := len(j.Frames)
			for k, raw := range j.Frames {
				r, err := record.NormalReference(raw)
				if err != nil {
					t.Fatal(err)
				}
				if r.Stream != stream {
					continue
				}
				if at > 0 && r.Sequence >= at {
					place = min(place, k)
					continue
				}
				before = append(before, r)
			}
			raw := encode(record.NormalRecord{Stream: stream, Sequence: uint64(len(before)) + 1, Creator: creator, Operation: uid(0x7f), Observed: record.Time{Seconds: 9}, Payload: make(before)})
			if ref, err = record.NormalReference(raw); err != nil {
				t.Fatal(err)
			}
			out.Journals[i].Frames = slices.Insert(slices.Clone(j.Frames), place, raw)
			return ref
		}
		t.Fatal("no such journal")
		return ref
	}
	report = insert(first.Stream, next, at, func(before []record.NormalRef) any {
		p := record.LifetimeReport{Authority: hash, Old: old, Successor: next, Attempt: uid(0x7d), VerifiedThrough: uint64(len(before)), Last: &before[len(before)-1], Exclusion: record.Hash{7}}
		if x.floor > 0 {
			p.Floor = &record.ReportFloor{Slot: 2, Through: x.floor, Last: before[x.floor-1], Prefix: record.Hash{8}}
		}
		for _, ref := range before {
			if ref.Creator != old || ref.Sequence <= x.floor {
				continue
			}
			switch ref.Kind {
			case record.NormalFragmentKind:
				p.Fragments = append(p.Fragments, ref)
			case record.NormalChoiceKind:
				p.Choices = append(p.Choices, ref)
			case record.NormalResultKind:
				p.Results = append(p.Results, ref)
			}
		}
		return p
	})
	if x.seal {
		insert(grantRef.Stream, running.Successor.Sequencer, sealAt, func([]record.NormalRef) any {
			p := record.LifetimeSeal{Authority: hash, Old: old, Successor: next, Attempt: uid(0x7d), State: 1, IssuedThrough: n, Exclusion: record.Hash{7}, Reports: []record.NormalRef{report}}
			if x.open {
				p.State, p.Grants, p.Unresolved = 2, []record.NormalRef{grantRef}, []record.NormalRef{grantRef}
			}
			return p
		})
	}
	return out
}

// A report of a return lies behind a start and names frames below it, with a floor below the
// start's cut or above it. The checkpoint behind the start is what the one from the baseline is.
// Once A sealed the return no mixed checkpoint is made from any place, by name, whether the next
// launch declined a slot or not: the typed graph takes a seal only beside the installed authority,
// and no capture hands it that. Both parents refuse as well.
func TestReviewMerge80AReturnBehindAStart(t *testing.T) {
	taken, refused := 0, 0
	review6bNextWorld(t, func(w *crashWorld, in origintxn.RecoverInput) {
		running := runningEvidence(t, in, 0)
		kinds := review5fKinds(t, in, 0)
		var n uint64
		for k := range kinds {
			if kinds[k] == record.NormalGrantKind {
				n = max(n, k)
			}
		}
		var starts []*origintxn.Start
		for k := uint64(1); k < n; k++ {
			if p, ok := review6bAt(t, running, k); ok {
				if s, err := review6bWhole(t, running, p); err == nil {
					starts = append(starts, s)
				}
			}
		}
		if len(starts) < 3 {
			t.Fatal("no starts below the last write")
		}
		t.Logf("slot %d, %d starts, the last at %d", n, len(starts), starts[len(starts)-1].Checkpoint.Mixed.Place.Slot.Serial)
		for _, x := range []merge80Return{{}, {floor: 1}, {floor: 3}, {floor: 9}, {seal: true}, {seal: true, floor: 3}, {open: true, seal: true}, {open: true, seal: true, floor: 3}} {
			bad := x.in(t, running, n)
			p, ok := review6bAt(t, bad, n)
			if !ok {
				t.Fatal("no place")
			}
			view := review6bView(t, bad)
			if x.open { // the recovery of the prefix refuses the next launch's fragment, and the capture the seal
				_, errR := origintxn.RecoverPrefix(bad, p)
				if !errors.Is(errR, origintxn.ErrContradiction) || !strings.Contains(errR.Error(), "a fragment encloses another origin's grant") {
					t.Errorf("%+v: the prefix: %v", x, errR)
				}
				for _, s := range append([]*origintxn.Start{nil}, starts...) {
					meta, v := mixedMeta(), viewBehind(view, p)
					if s != nil {
						meta.Start, v = &s.Checkpoint, viewBehind(view, from(p, s))
					}
					_, err := closure.CaptureMixed(v, meta, record.MixedChain{Version: 3, Place: p.Cut, History: record.Hash{1}})
					if refused++; err == nil || !strings.Contains(err.Error(), "seal missing installed authority") {
						t.Errorf("%+v: the capture behind %v: %v", x, s != nil, err)
					}
				}
				continue
			}
			whole, errW := review6bWhole(t, bad, p)
			t.Logf("%+v from the baseline: %v", x, errW)
			if (errW == nil) == x.seal || x.seal && !strings.Contains(errW.Error(), "seal missing installed authority") {
				t.Errorf("%+v from the baseline: %v", x, errW)
			}
			for _, s := range []*origintxn.Start{starts[0], starts[len(starts)/2], starts[len(starts)-1]} {
				next, _, err := w.nextStart(view, bad, p, s)
				k := s.Checkpoint.Mixed.Place.Slot.Serial
				if (err == nil) != (errW == nil) || err != nil && !strings.Contains(err.Error(), "seal missing installed authority") {
					t.Errorf("%+v behind %d: %v", x, k, err)
				}
				if err == nil {
					taken++
					if !sameFacts(t, whole, next.Checkpoint.Mixed) {
						t.Errorf("%+v behind %d: other facts", x, k)
					}
				} else {
					refused++
				}
			}
		}
	})
	if taken == 0 || refused == 0 {
		t.Fatal(taken, refused)
	}
}
