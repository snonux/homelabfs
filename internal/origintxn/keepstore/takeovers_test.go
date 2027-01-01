package keepstore

import (
	"bytes"
	"context"
	"errors"
	"path"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/vfs"
)

const takeoverDir = "recovery/takeovers"

func id(n byte) record.UUID {
	return record.UUID{n, n, n, n, n, n, 0x40 | n&0xf, n, 0x80 | n&0xf, n, n, n, n, n, n, n}
}

// authority is number n of one line of authorities.
func authority(n uint64) record.NormalAuthority {
	nodes := []record.UUID{id(1), id(2), id(3)}
	return record.NormalAuthority{Cluster: id(4), Registry: id(5), RegistryRevision: n, RecoveryGeneration: id(6), Closure: id(7), ManifestVersion: n, ManifestSHA256: record.Hash{1},
		Admitted: nodes, Volumes: []record.NormalVolume{{Volume: id(8), Generation: id(9), Configuration: id(10), Epoch: n, Replicas: nodes}},
		Sequencer: record.Launch{Node: id(1), Incarnation: id(11)}, OwnerPartner: record.Launch{Node: id(2), Incarnation: id(12)}, FenceLineage: []record.Hash{{2}}}
}

func hashOf(t *testing.T, a record.NormalAuthority) record.Hash {
	t.Helper()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// taken is the evidence of the takeover by authority n, with every field in use. The frames of
// journals have to be real ones, so those are tested over real histories (internal/replication/sequencer).
func taken(t *testing.T, n uint64) origintxn.Takeover {
	t.Helper()
	x := origintxn.Takeover{Successor: authority(n), Baseline: record.Hash{3}, Gone: []record.Launch{authority(1).Sequencer, {Node: id(3), Incarnation: id(13)}},
		Journals: []origintxn.Journal{{Node: id(1)}, {Node: id(2)}}}
	for i := uint64(1); i < n; i++ {
		x.Predecessors = append(x.Predecessors, authority(i))
	}
	first := hashOf(t, authority(1))
	s := record.OriginStream{Cluster: id(4), Volume: id(8), Generation: id(9), Configuration: id(10), Epoch: 1, Origin: id(1), Journal: id(14)}
	ref := func(n uint64) record.NormalRef {
		return record.NormalRef{Stream: s, Sequence: n, Creator: authority(1).Sequencer, Kind: record.NormalGrantKind, SHA256: record.Hash{byte(n)}}
	}
	third := ref(3)
	x.Witnesses = []origintxn.Witness{
		{Authority: first, Ledger: [][]byte{{1, 2}, {3}}, Disk: selection.Disk{Node: id(1), Unread: "a file", Mark: "set aside", Selected: 7,
			Ends:       []selection.End{{Stream: s, First: 1, Through: 3, Frames: map[uint64]record.NormalRef{1: ref(1), 2: ref(2), 3: ref(3)}}, {Stream: s, First: 1, Frames: map[uint64]record.NormalRef{}}},
			Statements: []selection.Statement{{Stream: s, Through: 2}, {Stream: s, Frame: &third}}}},
		{Authority: first, Disk: selection.Disk{Node: id(2)}},
	}
	for _, e := range evidence() {
		e.Authority = first
		x.Equivalents = append(x.Equivalents, e)
	}
	x.Lost = []record.Hash{first}
	return x
}

func openTakeovers(t *testing.T, b Backend, limits Limits) *Takeovers {
	t.Helper()
	s, err := OpenTakeovers(t.Context(), b, takeoverDir, limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestATakeoverHasOneEncoding(t *testing.T) {
	t.Run("one is lost", func(t *testing.T) { hasOneEncoding(t, taken(t, 3)) })
	t.Run("a partner too", func(t *testing.T) { hasOneEncoding(t, lostPartner(taken(t, 3))) })
}

// lostPartner is x with the last authority before it as one whose B was lost beside an A that stayed.
func lostPartner(x origintxn.Takeover) origintxn.Takeover {
	h, err := record.NormalAuthorityHash(x.Predecessors[len(x.Predecessors)-1])
	if err != nil {
		panic(err)
	}
	x.LostPartners = []record.Hash{h}
	return x
}

// Without a lost partner the bytes are those that a build of before writes and reads. With one they begin with another version, which that
// build refuses, and an empty list in that version is refused here.
func TestOnlyALostPartnerNeedsTheLaterVersion(t *testing.T) {
	x := taken(t, 3)
	before, err := encodeTakeover(x)
	if err != nil || !bytes.HasPrefix(before, []byte("HFSTAKE\x02")) {
		t.Fatalf("%v: %q", err, before[:8])
	}
	after, err := encodeTakeover(lostPartner(x))
	if err != nil || !bytes.HasPrefix(after, []byte("HFSTAKE\x03")) || len(after) != len(before)+8+len(record.Hash{}) || !bytes.Equal(after[8:len(before)], before[8:]) {
		t.Fatalf("%v: %d bytes, and %d", err, len(after), len(before))
	}
	empty := append(append([]byte("HFSTAKE\x03"), before[8:]...), make([]byte, 8)...)
	older := append([]byte("HFSTAKE\x02"), after[8:]...)
	for what, raw := range map[string][]byte{"an empty list": empty, "a list in the version before": older} {
		if _, err := decodeTakeover(raw); err == nil {
			t.Errorf("%s is taken", what)
		}
		if _, _, err := scanTakeover(bytes.NewReader(raw), int64(len(raw)), nil); err == nil {
			t.Errorf("a scan takes %s", what)
		}
	}
}

func hasOneEncoding(t *testing.T, want origintxn.Takeover) {
	t.Helper()
	raw, err := encodeTakeover(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeTakeover(raw)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v: %+v, want %+v", err, got, want)
	}
	for n := range raw {
		if _, err := decodeTakeover(raw[:n]); err == nil {
			t.Fatalf("the first %d bytes are taken", n)
		}
	}
	if _, err := decodeTakeover(append(slices.Clone(raw), 0)); err == nil {
		t.Fatal("a longer one is taken")
	}
	other := 0
	for i := range raw { // a changed byte is refused, or it is another takeover with its own bytes
		for _, x := range []byte{1, 0x80, 0xff} {
			bad := slices.Clone(raw)
			bad[i] ^= x
			got, err := decodeTakeover(bad)
			if err != nil {
				continue
			}
			other++
			if again, err := encodeTakeover(got); err != nil || !bytes.Equal(again, bad) || reflect.DeepEqual(got, want) {
				t.Fatalf("byte %d: read as what has other bytes: %v", i, err)
			}
		}
	}
	if other == 0 {
		t.Fatal("no change was another takeover")
	}
}

func TestTakeoversOfOneLine(t *testing.T) {
	d := disk(t, 1, vfs.Lose)
	s := openTakeovers(t, d, Limits{})
	for _, n := range []uint64{4, 2, 2, 3} { // also one that comes late, and one again
		if err := s.Keep(t.Context(), taken(t, n)); err != nil {
			t.Fatalf("takeover %d: %v", n, err)
		}
	}
	if len(s.names) != 3 {
		t.Fatalf("%d files", len(s.names))
	}
	if got, ok, err := s.Load(t.Context(), hashOf(t, authority(3))); err != nil || !ok || !reflect.DeepEqual(got, taken(t, 3)) {
		t.Fatalf("behind one that was kept twice: %v %v", ok, err)
	}
	sibling := func(n uint64) record.NormalAuthority { // another one in the place of n
		a := authority(n)
		a.ManifestSHA256[0]++
		return a
	}
	edit := func(n uint64, f func(*origintxn.Takeover)) origintxn.Takeover {
		x := taken(t, n)
		f(&x)
		return x
	}
	for name, x := range map[string]origintxn.Takeover{
		"other evidence of one that is kept": edit(3, func(x *origintxn.Takeover) { x.Gone = x.Gone[1:] }),
		"the disk of A that is not lost":     edit(3, func(x *origintxn.Takeover) { x.Lost = nil }),
		"a lost partner that it had not":     edit(3, func(x *origintxn.Takeover) { *x = lostPartner(*x) }),
		"a list that lacks an authority":     edit(5, func(x *origintxn.Takeover) { x.Predecessors = slices.Delete(x.Predecessors, 2, 3) }),
		"a list that lacks the last one":     edit(5, func(x *origintxn.Takeover) { x.Predecessors = x.Predecessors[:3] }),
		"another authority in the list":      edit(5, func(x *origintxn.Takeover) { x.Predecessors[1] = sibling(2) }),
		"one that is not in a later list":    edit(3, func(x *origintxn.Takeover) { x.Successor = sibling(3) }),
	} {
		if err := s.Keep(t.Context(), x); !errors.Is(err, ErrDiffer) {
			t.Errorf("%s: %v", name, err)
		}
	}
	one := openTakeovers(t, disk(t, 1, vfs.Lose), Limits{}) // it has the last one only
	if err := one.Keep(t.Context(), taken(t, 4)); err != nil {
		t.Fatal(err)
	}
	for _, n := range []uint64{3, 5} {
		if err := one.Keep(t.Context(), edit(n, func(x *origintxn.Takeover) { x.Predecessors[1] = sibling(2) })); !errors.Is(err, ErrDiffer) {
			t.Errorf("another authority in the list of %d, held against that of 4: %v", n, err)
		}
	}
	for name, x := range map[string]origintxn.Takeover{
		"no authority before":               edit(3, func(x *origintxn.Takeover) { x.Predecessors, x.Witnesses = nil, nil }),
		"an authority twice":                edit(3, func(x *origintxn.Takeover) { x.Predecessors[1] = x.Predecessors[0] }),
		"a start and a baseline":            edit(3, func(x *origintxn.Takeover) { x.Start[0] = 1 }),
		"neither":                           edit(3, func(x *origintxn.Takeover) { x.Baseline = record.Hash{} }),
		"a disk of the successor":           edit(3, func(x *origintxn.Takeover) { x.Witnesses[1].Authority = hashOf(t, x.Successor) }),
		"a copy of the successor's journal": edit(3, func(x *origintxn.Takeover) { x.Equivalents[0].Authority = hashOf(t, x.Successor) }),
		"a lost disk of the successor":      edit(3, func(x *origintxn.Takeover) { x.Lost[0] = hashOf(t, x.Successor) }),
		"a lost partner of the successor":   edit(3, func(x *origintxn.Takeover) { x.LostPartners = []record.Hash{hashOf(t, x.Successor)} }),
		"a frame that is none":              edit(3, func(x *origintxn.Takeover) { x.Journals[0].Frames = [][]byte{{1}} }),
	} {
		if err := s.Keep(t.Context(), x); !errors.Is(err, origintxn.ErrContradiction) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := errors.Join(s.Close()); err != nil {
		t.Fatal(err)
	}
	s = openTakeovers(t, d, Limits{})
	for n := uint64(2); n < 6; n++ {
		got, ok, err := s.Load(t.Context(), hashOf(t, authority(n)))
		digest, has := s.Digest(hashOf(t, authority(n)))
		if err != nil || ok != (n < 5) || has != ok || ok && (!reflect.DeepEqual(got, taken(t, n)) || digest == record.Hash{}) {
			t.Errorf("takeover %d: %v %v %+v", n, ok, err, got)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Load(t.Context(), hashOf(t, authority(2))); err == nil {
		t.Error("a closed store is read")
	}
	if err := s.Keep(t.Context(), taken(t, 5)); err == nil {
		t.Error("a closed store keeps")
	}
}

// The power goes at each step of a Keep. Behind it the takeover is there whole or not at all, and
// it is there if Keep had said so. The one before stays.
func TestAPowerCutLeavesAWholeTakeoverOrNone(t *testing.T) {
	seen := map[bool]int{}
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random} {
		for at := 1; ; at++ {
			d := disk(t, uint64(at), loss) //nolint:gosec // small
			f := &failing{Simulator: d}
			s := openTakeovers(t, f, Limits{})
			if err := s.Keep(t.Context(), taken(t, 2)); err != nil {
				t.Fatal(err)
			}
			f.at, f.ops = at, 0
			err := s.Keep(t.Context(), taken(t, 3))
			if err != nil {
				if !errors.Is(err, errCut) || !errors.Is(err, ErrUncertain) {
					t.Fatal(err)
				}
				if _, _, err := s.Load(t.Context(), hashOf(t, authority(2))); !errors.Is(err, ErrUncertain) {
					t.Fatalf("a store is read after a failed write: %v", err)
				}
				if _, ok := s.Digest(hashOf(t, authority(3))); ok {
					t.Fatal("a digest of what may not be there")
				}
			}
			d.Crash()
			s = openTakeovers(t, d, Limits{})
			for n := uint64(2); n < 4; n++ {
				got, ok, errL := s.Load(t.Context(), hashOf(t, authority(n)))
				if errL != nil || ok && !reflect.DeepEqual(got, taken(t, n)) || !ok && (n == 2 || err == nil) {
					t.Fatalf("loss %d, cut %d: takeover %d: %v %v", loss, at, n, ok, errL)
				}
				seen[ok]++
			}
			if errK := s.Keep(t.Context(), taken(t, 3)); errK != nil {
				t.Fatalf("loss %d, cut %d: again: %v", loss, at, errK)
			}
			if err == nil {
				break
			}
			if at > 100 {
				t.Fatal("the cuts do not end")
			}
		}
	}
	if seen[false] == 0 {
		t.Error("no cut left nothing")
	}
}

func TestDamagedTakeoversAreRefused(t *testing.T) {
	two := func(t *testing.T) (*vfs.Simulator, []string) {
		d := disk(t, 1, vfs.Lose)
		s := openTakeovers(t, d, Limits{})
		for n := uint64(2); n < 4; n++ {
			if err := s.Keep(t.Context(), taken(t, n)); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		return d, s.names
	}
	for name, damage := range map[string]func(ctx context.Context, d *vfs.Simulator, names []string) error{
		"the first is gone": func(ctx context.Context, d *vfs.Simulator, names []string) error {
			return d.Unlink(ctx, path.Join(takeoverDir, names[0]))
		},
		"a changed byte": func(ctx context.Context, d *vfs.Simulator, names []string) error {
			return write(ctx, d, path.Join(takeoverDir, names[1]), []byte{0xff}, 300)
		},
	} {
		d, names := two(t)
		if err := damage(t.Context(), d, names); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenTakeovers(t.Context(), d, takeoverDir, Limits{}); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
	d, names := two(t) // it is damaged while the store is open
	s := openTakeovers(t, d, Limits{})
	if err := write(t.Context(), d, path.Join(takeoverDir, names[1]), []byte{0xff}, 300); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Load(t.Context(), hashOf(t, authority(3))); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a changed byte below an open store: %v", err)
	}

	if _, err := Open(t.Context(), d, takeoverDir, Limits{}); !errors.Is(err, vfs.ErrLocked) {
		t.Errorf("a second store of the directory: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	d, _ = two(t)
	if _, err := Open(t.Context(), d, takeoverDir, Limits{}); !errors.Is(err, ErrCorrupt) {
		t.Errorf("takeovers as a store of copies: %v", err)
	}
	c := open(t, d, Limits{})
	if err := errors.Join(c.Keep(t.Context(), evidence()), c.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenTakeovers(t.Context(), d, dir, Limits{}); !errors.Is(err, ErrCorrupt) {
		t.Errorf("copies as a store of takeovers: %v", err)
	}
	s = openTakeovers(t, disk(t, 1, vfs.Lose), Limits{Records: 1})
	if err := errors.Join(s.Keep(t.Context(), taken(t, 2)), s.Keep(t.Context(), taken(t, 2))); err != nil {
		t.Fatal(err)
	}
	if err := s.Keep(t.Context(), taken(t, 3)); !errors.Is(err, ErrFull) {
		t.Errorf("one too many: %v", err)
	}
	if _, ok, err := s.Load(t.Context(), hashOf(t, authority(2))); !ok || err != nil {
		t.Errorf("a full store does not go on: %v %v", ok, err)
	}
}
