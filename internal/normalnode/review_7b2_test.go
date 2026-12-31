package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

// seen7b2 is what one frame says of slots, found without phaseSlot, slotOf and factsOf.
type seen7b2 struct {
	slot, selected     uint64
	phase, enclosed    bool
	authority, refused bool // of the authority that is asked for; what slotOf refuses
}

func sees7b2(t *testing.T, raw []byte, hash record.Hash) (out seen7b2) {
	t.Helper()
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	p := r.Payload
	if f, ok := p.(record.OriginFragment); ok {
		in, err := record.DecodeNormal(f.GrantBytes)
		if err != nil {
			t.Fatal(err)
		}
		p, out.enclosed = in.Payload, true
	}
	var slot record.OrderedSlot
	if h, ok := record.PhaseGrant(p); ok {
		slot, out.phase, out.refused = h.Slot, true, out.enclosed
	}
	switch p := p.(type) {
	case record.NormalGrant:
		slot = p.Slot
	case record.OriginChoice:
		slot = p.Slot
	case record.MemoryAcceptance:
		slot = p.Slot
	case record.SlotSelection:
		slot, out.selected = p.Slot, p.Slot.Serial
	case record.NormalResult:
		slot, out.selected = p.Selected.Slot, p.Selected.Slot.Serial
	}
	if out.authority = slot.Authority == hash; !out.authority {
		out.slot, out.selected = 0, 0
		return out
	}
	out.slot = slot.Serial
	return out
}

// A look at a disk with a copy of A's journal says of slots and transactions what its frames say, also one that has read a part of the
// copy before. Without a transaction there is no word of one, and with one the plan has the block of a transaction and none of damage.
func TestReview7b2TheLookOverAGrowingCopy(t *testing.T) {
	for _, renames := range []int{0, 1, 3} {
		t.Run(fmt.Sprint(renames), func(t *testing.T) {
			t.Parallel()
			m := mix7b(t, 9980+uint64(renames), vfs.Lose)
			if !m.begin() {
				t.Fatal("dark")
			}
			for n := range 4 {
				if n < renames && !m.work(n+1) {
					t.Fatal("dark")
				}
				m.asks(fmt.Sprintf("own%d", n))
				m.asksOfC(fmt.Sprintf("ofc%d", n))
			}
			m.power[roleA].cut()
			m.net.settle()
			m.over(t)
			stream, frames := m.ofA7b()
			hash := m.promise.PredecessorAuthority
			kept := m.reportOf(roleC)
			own := kept.look(t.Context()) // C's own journal alone
			if own.transaction != "" {
				t.Fatalf("C's own journal has a transaction: %q", own.transaction)
			}
			rng := rand.New(rand.NewPCG(7, uint64(renames)))
			kinds := map[string]int{}
			for at := 0; at < len(frames); {
				next := min(len(frames), at+1+rng.IntN(9))
				m.puts7b(roleC, stream, frames[at:next])
				at = next
				slot, selected, phase, named := own.slot, own.selected, uint64(0), uint64(0)
				for i, raw := range frames[:at] {
					s := sees7b2(t, raw, hash)
					slot, selected = max(slot, s.slot), max(selected, s.selected)
					if s.phase {
						phase = uint64(i) + 1
					}
					if s.slot > 0 {
						named = uint64(i) + 1
					}
					if at == len(frames) && s.phase {
						kinds[fmt.Sprintf("enclosed %t", s.enclosed)]++
					}
				}
				for name, r := range map[string]*nodeReport{"kept": kept, "fresh": m.reportOf(roleC)} {
					d := r.look(t.Context())
					i := slices.IndexFunc(d.streams, func(s planStream) bool { return s.stream == stream })
					if i < 0 || d.streams[i].err != nil && !onlyErrors(d.streams[i].err, errOwnUnknown) {
						t.Fatalf("%s, %d frames: %+v", name, at, d.doubt())
					}
					f := d.streams[i].facts
					if d.slot != slot || d.selected != selected || f.transaction != phase || f.slotAt != named || (d.transaction != "") != (phase > 0) {
						t.Fatalf("%s, %d frames: slot %d for %d, selected %d for %d, transaction at %d for %d, slot at %d for %d, %q", name, at, d.slot, slot, d.selected, selected, f.transaction, phase, f.slotAt, named, d.transaction)
					}
					var l planLines
					planFacts{self: r.self, authority: m.old, hash: hash, disk: d}.diskBlocks(&l)
					if text := fmt.Sprintf("%+v", l); strings.Contains(text, BlockTransaction) != (phase > 0) || strings.Contains(text, "corruption") {
						t.Fatalf("%s, %d frames: %s", name, at, text)
					}
				}
			}
			if (kinds["enclosed true"] > 0) != (renames > 0) {
				t.Fatal(kinds)
			}
			t.Logf("%d frames, phases: %v", len(frames), kinds)
		})
	}
}

// Of each frame that slotOf takes, and that is no phase, the facts are those of before, field by field: old is the code before the cure.
func TestReview7b2OnlyPhasesChangeTheFacts(t *testing.T) {
	m := mix7b(t, 9990, vfs.Lose)
	if !m.begin() {
		t.Fatal("dark")
	}
	m.works(rand.New(rand.NewPCG(4, 7)), 10)
	m.power[roleA].cut()
	m.net.settle()
	m.over(t)
	stream, frames := m.ofA7b()
	b, err := m.both()
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range b.Disks[0].Journals {
		frames = append(frames, j.Frames...)
	}
	hash := m.promise.PredecessorAuthority
	same, phases, fragments := 0, 0, 0
	for _, raw := range frames {
		named, err := record.DecodeNamed(raw)
		if err != nil {
			t.Fatal(err)
		}
		ref := named.Ref
		d := planDisk{self: m.launches[roleB][0].Node, authority: m.old}
		s := &planStream{stream: ref.Stream}
		for _, h := range []record.Hash{hash, {9}} { // the authority of the frames, and another one
			f, err := d.factsOf(s, raw, named, h)
			if err != nil {
				t.Fatalf("frame %d of %s, kind %d: %v", ref.Sequence, ref.Stream.Journal, ref.Kind, err)
			}
			r, _ := record.DecodeNormal(raw)
			slot, named, old := slotOf(r.Payload)
			want := f
			want.slot, want.slotAt, want.selected, want.transaction = 0, 0, 0, 0
			x := sees7b2(t, raw, h)
			if x.phase {
				want.transaction = ref.Sequence
				phases++
				if x.enclosed {
					fragments++
				}
				if (old != nil) != x.enclosed || named {
					t.Fatalf("slotOf takes a phase: %v", old)
				}
				slot, named = record.OrderedSlot{}, false
				if x.authority {
					want.slot, want.slotAt = x.slot, ref.Sequence
				}
			} else if same++; old != nil {
				t.Fatal(old)
			}
			_, sel := r.Payload.(record.SlotSelection)
			if p, ok := r.Payload.(record.NormalResult); ok {
				slot, named, sel = p.Selected.Slot, true, true
			}
			if named && slot.Authority == h {
				if want.slot, want.slotAt = slot.Serial, ref.Sequence; sel {
					want.selected = slot.Serial
				}
			}
			if !reflect.DeepEqual(f, want) {
				t.Fatalf("kind %d: %+v, and before %+v", ref.Kind, f, want)
			}
		}
	}
	if same == 0 || fragments == 0 {
		t.Fatal("nothing shown", same, phases, fragments)
	}
	t.Logf("%s: %d frames as before, %d phases, %d of them in fragments", stream.Journal, same, phases, fragments)
}

// The edges of fromItsStart: whose journal, which of the two lists has the first frame, and none.
func TestReview7b2FromItsStart(t *testing.T) {
	k := newKeeping(t, 9991, 1, false)
	k.power[roleA].cut()
	k.net.settle()
	b, err := k.both()
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(b.Disks[0].Journals, func(j survey.Journal) bool { return len(j.Frames) > 3 })
	j := b.Disks[0].Journals[at]
	left := func(n uint64) []survey.Left {
		ref, err := record.NormalReference(j.Frames[0])
		if err != nil {
			t.Fatal(err)
		}
		ref.Sequence = n
		return []survey.Left{{Ref: ref}}
	}
	other := j
	other.Stream.Epoch++
	other.Frames = j.Frames[2:]
	for name, x := range map[string]struct {
		j       survey.Journal
		refused bool
	}{
		"whole":                          {j, false},
		"no frame":                       {survey.Journal{Stream: j.Stream}, false},
		"from 2 on":                      {survey.Journal{Stream: j.Stream, Frames: j.Frames[1:]}, true},
		"the last one alone":             {survey.Journal{Stream: j.Stream, Frames: j.Frames[len(j.Frames)-1:]}, true},
		"from 2 on, and 1 was left":      {survey.Journal{Stream: j.Stream, Frames: j.Frames[1:], Left: left(1)}, false},
		"from 3 on, and 2 was left":      {survey.Journal{Stream: j.Stream, Frames: j.Frames[2:], Left: left(2)}, true},
		"from 1 on, and a later is left": {survey.Journal{Stream: j.Stream, Frames: j.Frames, Left: left(90)}, false},
		"only left, from 7 on":           {survey.Journal{Stream: j.Stream, Left: left(7)}, true},
		"only left, from 1 on":           {survey.Journal{Stream: j.Stream, Left: left(1)}, false},
		"of another epoch":               {other, false},
	} {
		if err := fromItsStart(k.old, x.j); (err != nil) != x.refused || x.refused && !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := fromItsStart(k.old, survey.Journal{Stream: j.Stream, Frames: [][]byte{{1, 2}}}); err == nil {
		t.Error("a frame that has no name passes")
	}
	// each journal of the pair, not only B's: a copy or C's own without its beginning is refused too
	for i := range b.Disks[0].Journals {
		if len(b.Disks[0].Journals[i].Frames) < 2 {
			continue
		}
		x := b
		x.Disks = slices.Clone(b.Disks)
		js := slices.Clone(b.Disks[0].Journals)
		js[i].Frames = js[i].Frames[1:]
		x.Disks[0].Journals, x.Disks[1].Journals = js, js
		if _, err := k.evidenceOf(x); !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("journal %d without its first frame: %v", i, err)
		}
	}
}
