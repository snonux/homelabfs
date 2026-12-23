package apply

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Storage step S6 (B4): DropTo forgets the applied history at and below a
// trim floor, only for a SEAL with exactly the digests this history
// computed, and keeps the window's selection and chain.

// windowFixture journals creates with a SEAL after each of the first
// three, then a SEAL followed only by an unselected frame, and replays it.
func windowFixture(t *testing.T) (*fixture, Result) {
	t.Helper()
	f := newFixture(t, "sim")
	f.config.Storage.Reuse = true
	for i, name := range []string{"a", "b", "c"} {
		f.create(name, oid(uint64(30+i)))
		if err := f.writer.Seal(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	f.next++
	f.append(uid(f.next), record.HandlePin{Pin: uid(70), Object: oid(30), ServingGeneration: uid(71), Incarnation: uid(7), Reasons: 7}, false)
	r, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), f.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Store.Close() })
	if len(r.history.seals) != 3 {
		t.Fatalf("fixture: %d seals", len(r.history.seals))
	}
	return f, r
}

func sealMark(a sealAt, slots uint64) index.Mark {
	return index.Mark{Frame: indexFrame(a.ref), History: a.chain, Prefix: a.prefix, Slots: slots}
}

func TestDropToForgetsThroughTheFloor(t *testing.T) {
	_, r := windowFixture(t)
	h := &r.history
	total := len(h.entries)
	floor := sealMark(h.seals[1], 1)
	seq := floor.Frame.Position.Sequence
	selected := 0
	for _, k := range h.selected {
		if uint64(k) >= seq {
			selected++
		}
	}
	below := h.entries[0]
	// The fixture's structural frames share one ID, which frames above the
	// floor carry too; only the others are dropped.
	want := 0
	for _, e := range h.entries[:seq] {
		if !slices.ContainsFunc(h.entries[seq:], func(k segment.Entry) bool {
			return k.Record.Header.Operation == e.Record.Header.Operation
		}) {
			want++
		}
	}
	dropped, err := r.DropTo(floor)
	if err != nil {
		t.Fatal(err)
	}
	if want == 0 || len(dropped) != want || h.base != seq || h.anchor != floor || r.selection.Anchor != floor {
		t.Fatalf("dropped %d base %d", len(dropped), h.base)
	}
	if len(h.entries) != total-int(seq) || h.entries[0].Reference.Position.Sequence != seq+1 {
		t.Fatalf("window starts at %d", h.entries[0].Reference.Position.Sequence)
	}
	if len(h.selected) != selected || selected == 0 || len(r.selection.Effects) != len(h.selected) || len(h.seals) != 1 {
		t.Fatalf("selected %d effects %d seals %d", len(h.selected), len(r.selection.Effects), len(h.seals))
	}
	for i, k := range h.selected {
		if r.selection.Effects[i] != h.entries[k].Reference {
			t.Fatal("selection does not match the window")
		}
	}
	if again, err := r.DropTo(floor); err != nil || again != nil {
		t.Fatalf("repeated drop: %v %v", again, err)
	}
	if _, err := prior(*h, h.entries[len(h.entries)-1], below.Reference); !errors.Is(err, fsapi.Stale) {
		t.Fatal("prior below the floor accepted")
	}
}

func TestDropToRefusals(t *testing.T) {
	_, base := windowFixture(t)
	last := base.history.seals[2]
	cases := map[string]func(Result) index.Mark{
		"chain": func(r Result) index.Mark {
			m := sealMark(r.history.seals[0], 1)
			m.History[0] ^= 1
			return m
		},
		"prefix": func(r Result) index.Mark {
			m := sealMark(r.history.seals[0], 1)
			m.Prefix[0] ^= 1
			return m
		},
		"not a seal": func(r Result) index.Mark {
			m := sealMark(r.history.seals[1], 1)
			m.Frame.Position.Sequence--
			return m
		},
		"slots": func(r Result) index.Mark { return sealMark(r.history.seals[0], r.Slots+1) },
		"no selected frame left": func(Result) index.Mark {
			return sealMark(last, 1)
		},
	}
	for name, mark := range cases {
		t.Run(name, func(t *testing.T) {
			_, r := windowFixture(t)
			h := r.history
			if _, err := r.DropTo(mark(r)); !errors.Is(err, fsapi.Stale) {
				t.Fatalf("got %v", err)
			}
			if r.history.base != 0 || len(r.history.entries) != len(h.entries) {
				t.Fatal("refused drop changed the history")
			}
			if _, err := r.DropTo(sealMark(r.history.seals[0], 1)); !errors.Is(err, fsapi.Unavailable) {
				t.Fatalf("result not poisoned: %v", err)
			}
		})
	}
}
