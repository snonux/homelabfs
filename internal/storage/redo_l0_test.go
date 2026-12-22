package storage

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// redoFixture is a complete, valid redo bucket for epoch 7 with two
// objects: x present (8192 bytes), y absent and created by the plan, its
// L0 key starting with 1 as an acceptance key does.
type redoFixture struct {
	epoch   uint64
	record  [32]byte
	plan    RedoPlan
	header  redoHeader
	entries map[[16]byte]L0Entry
	accepts map[string]acceptance
	pass    uint32
	count   uint64
}

func newRedoFixture() *redoFixture {
	x, y := objectID(20), objectID(firstByte(1, 21))
	f := &redoFixture{epoch: 7, record: [32]byte{1, 2, 3}, pass: 1}
	f.plan = RedoPlan{Frames: 3, End: RedoEnd{Sequence: 99, Frame: [32]byte{9}, Chain: [32]byte{8}}, Objects: map[fsapi.ObjectID]*PlanObject{
		x: {Create: -1, Reclaim: -1}, y: {Create: 0, Reclaim: -1},
	}}
	f.entries = map[[16]byte]L0Entry{x.Allocation: {Present: true, Length: 8192}, y.Allocation: {}}
	f.accepts = map[string]acceptance{string(acceptKey(x, 1)): {ClauseT, 1, 7}}
	f.count = 1
	f.header = redoHeader{Epoch: 7, Record: f.record, End: f.plan.End}
	return f
}

// write stores the fixture in a model index and returns the index.
func (f *redoFixture) write(t *testing.T, edit func(w index.Writer) error) *index.Model {
	t.Helper()
	m := index.NewModelLayout(false, index.V2)
	h := f.header
	h.Count = uint64(len(f.entries))
	h.Entries = entriesDigest(f.entries)
	err := m.Update(func(w index.Writer) error {
		if err := w.Put(index.Redo, redoHeaderKey, encodeHeader(h)); err != nil {
			return err
		}
		for k, e := range f.entries {
			if err := w.Put(index.Redo, k[:], encodeL0(e)); err != nil {
				return err
			}
		}
		for k, a := range f.accepts {
			if err := w.Put(index.Redo, []byte(k), encodeAccept(a)); err != nil {
				return err
			}
		}
		if err := w.Put(index.Redo, redoPassKey, beBytes32(f.pass)); err != nil {
			return err
		}
		if err := w.Put(index.Redo, redoCountKey, epochValue(f.count)); err != nil {
			return err
		}
		if edit != nil {
			return edit(w)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func beBytes32(v uint32) []byte { return []byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)} }

// check loads the bucket and runs the reader table.
func (f *redoFixture) check(m *index.Model, floored bool) (bool, error) {
	var st redoState
	err := m.View(func(r index.Reader) (e error) { st, e = loadRedo(r); return })
	if err != nil {
		return false, refuse("%v", err)
	}
	return checkRedo(st, f.epoch, f.record, floored, f.plan)
}

// TestRedoL0Reader (S6b commit 3): the reader table of plan section 2,
// one case per row, as pure functions over a model index.
func TestRedoL0Reader(t *testing.T) {
	type row struct {
		name    string
		mutate  func(f *redoFixture)
		edit    func(w index.Writer) error
		corrupt []byte // a key whose record CRC is broken
		empty   bool   // no bucket at all
		floored bool
		first   bool
		want    string // "" opens
	}
	x, z := objectID(20), objectID(30)
	rows := []row{
		{name: "no bucket: first pass", empty: true, floored: true, first: true},
		{name: "complete bucket: later pass", floored: true},
		{name: "header CRC", corrupt: redoHeaderKey, floored: true, want: "corrupt"},
		{name: "entry CRC", corrupt: x.Allocation[:], floored: true, want: "corrupt"},
		{name: "header version", edit: func(w index.Writer) error {
			raw := encodeHeader(redoHeader{})
			raw[3] = 2
			return w.Put(index.Redo, redoHeaderKey, raw)
		}, floored: true, want: "corrupt"},
		{name: "header length", edit: func(w index.Writer) error { return w.Put(index.Redo, redoHeaderKey, []byte{0, 0, 0, 1}) }, floored: true, want: "corrupt"},
		{name: "entry digest", edit: func(w index.Writer) error {
			return w.Put(index.Redo, x.Allocation[:], encodeL0(L0Entry{Present: true, Length: 4096}))
		}, floored: true, want: "corrupt"},
		{name: "stale epoch", mutate: func(f *redoFixture) { f.header.Epoch = 6 }, floored: true, want: "stale"},
		{name: "stale record digest", mutate: func(f *redoFixture) { f.header.Record = [32]byte{4} }, floored: true, want: "stale"},
		{name: "suffix end changed", mutate: func(f *redoFixture) { f.header.End.Sequence = 98 }, floored: true, want: "suffix changed between attempts"},
		{name: "missing entry", mutate: func(f *redoFixture) { delete(f.entries, x.Allocation); f.accepts = nil; f.count = 0 }, floored: true, want: "incomplete"},
		{name: "extra entry", mutate: func(f *redoFixture) { f.entries[z.Allocation] = L0Entry{Present: true, Length: 1} }, floored: true, want: "incomplete"},
		{name: "absent, neither created nor reclaimed", mutate: func(f *redoFixture) { f.entries[x.Allocation] = L0Entry{} }, floored: true, want: "missing payload"},
		{name: "absent, created", mutate: func(f *redoFixture) {}, floored: true},
		{name: "absent, reclaimed", mutate: func(f *redoFixture) {
			f.plan.Objects[objectID(firstByte(1, 21))] = &PlanObject{Create: -1, Reclaim: 2}
		}, floored: true},
		{name: "acceptance of an object outside X", mutate: func(f *redoFixture) {
			f.accepts[string(acceptKey(z, 0))] = acceptance{ClauseT, 1, 7}
			f.count = 2
		}, floored: true, want: "acceptance record corrupt"},
		{name: "acceptance of another epoch", mutate: func(f *redoFixture) {
			f.accepts[string(acceptKey(x, 1))] = acceptance{ClauseD, 1, 6}
		}, floored: true, want: "acceptance record corrupt"},
		{name: "acceptance count differs", mutate: func(f *redoFixture) { f.count = 2 }, floored: true, want: "acceptance records lost"},
		{name: "acceptance record deleted", edit: func(w index.Writer) error { return w.Delete(index.Redo, acceptKey(x, 1)) }, floored: true, want: "acceptance records lost"},
		{name: "bucket without a floor", floored: false, want: "names no floor"},
		{name: "no bucket, no floor", empty: true, floored: false},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			f := newRedoFixture()
			if r.mutate != nil {
				r.mutate(f)
			}
			var m *index.Model
			if r.empty {
				m = index.NewModelLayout(false, index.V2)
			} else {
				m = f.write(t, r.edit)
			}
			if r.corrupt != nil && !m.Corrupt(index.Redo, r.corrupt) {
				t.Fatal("no record to corrupt")
			}
			first, err := f.check(m, r.floored)
			switch {
			case r.want == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case r.want != "" && (err == nil || !strings.Contains(err.Error(), r.want) || !errors.Is(err, ErrReuseRefused)):
				t.Fatalf("got %v, want a refusal with %q", err, r.want)
			case err == nil && first != r.first:
				t.Fatalf("first pass %v, want %v", first, r.first)
			}
		})
	}

	// The guard rows (U1 and the corrupt guards).
	guards := []struct {
		name    string
		g       guardState
		floored bool
		frames  int
		want    string
	}{
		{"guard on, epoch P", guardState{true, true, 7, 7}, true, 3, ""},
		{"no guard, empty suffix", guardState{}, true, 0, ""},
		{"no guard, suffix (U1)", guardState{}, true, 3, "U1"},
		{"s6b-epoch alone", guardState{false, true, 0, 7}, true, 0, "guard corrupt"},
		{"s6b-open alone", guardState{true, false, 7, 0}, true, 0, "guard corrupt"},
		{"guard of another epoch", guardState{true, true, 6, 6}, true, 0, "guard corrupt"},
		{"s6b-open without a floor", guardState{true, true, 7, 7}, false, 0, "names no floor"},
		{"s6b-epoch without a floor", guardState{false, true, 0, 7}, false, 3, ""},
	}
	for _, g := range guards {
		err := checkGuard(g.g, 7, g.floored, g.frames)
		if g.want == "" && err != nil || g.want != "" && (err == nil || !strings.Contains(err.Error(), g.want)) {
			t.Errorf("%s: %v, want %q", g.name, err, g.want)
		}
	}
}
