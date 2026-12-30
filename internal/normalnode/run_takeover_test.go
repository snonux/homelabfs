package normalnode

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/vfs"
)

// takeoverDisks are the stores of A and of B, each beside the node's journals.
type takeoverDisks struct {
	t     *testing.T
	disks [2]*vfs.Simulator
	// before, if set, is asked before the store of a node is opened for a Keep.
	before func(role int) (keepstore.Backend, error)
	keeps  int
}

func newTakeoverDisks(w *powerWorld) *takeoverDisks {
	w.t.Helper()
	d := &takeoverDisks{t: w.t}
	for role := range d.disks {
		var err error
		if d.disks[role], err = vfs.NewSimulator(vfs.Config{Seed: uint64(role)}); err != nil { //nolint:gosec // small
			w.t.Fatal(err)
		}
	}
	w.hide = func(e *runEvidence) { e.Takeovers = d }
	return d
}

func (d *takeoverDisks) on(b keepstore.Backend, what func(*keepstore.Takeovers) error) error {
	s, err := keepstore.OpenTakeovers(d.t.Context(), b, "takeovers", keepstore.Limits{})
	if err != nil {
		return err
	}
	return errors.Join(what(s), s.Close())
}

func (d *takeoverDisks) Load(ctx context.Context, a record.Hash) (out origintxn.Takeover, found bool, err error) {
	for _, disk := range d.disks {
		err = errors.Join(err, d.on(disk, func(s *keepstore.Takeovers) error {
			x, ok, err := s.Load(ctx, a)
			if ok && found && !reflect.DeepEqual(x, out) {
				d.t.Error("A's disk and B's have different evidence of one takeover")
			}
			if ok {
				out, found = x, true
			}
			return err
		}))
	}
	return out, found, err
}

func (d *takeoverDisks) Keep(ctx context.Context, x origintxn.Takeover) error {
	d.keeps++
	for _, role := range []int{roleB, roleA} {
		b := keepstore.Backend(d.disks[role])
		if d.before != nil {
			var err error
			if b, err = d.before(role); err != nil {
				return err
			}
		}
		if err := d.on(b, func(s *keepstore.Takeovers) error { return s.Keep(ctx, x) }); err != nil {
			return err
		}
	}
	return nil
}

func (d *takeoverDisks) has(role int, a record.NormalAuthority) (x origintxn.Takeover, ok bool) {
	d.t.Helper()
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		d.t.Fatal(err)
	}
	if err := d.on(d.disks[role], func(s *keepstore.Takeovers) (err error) {
		x, ok, err = s.Load(d.t.Context(), hash)
		return err
	}); err != nil {
		d.t.Fatal(err)
	}
	return x, ok
}

// proves is what a node finds that proves the history of the authority that runs up to now, with
// before as the evidence of what came before it and the authority's own frames.
func (w *powerWorld) proves(before origintxn.Takeover) record.MixedChain {
	w.t.Helper()
	in := w.whileARuns()
	epoch := w.authority.Volumes[0].Epoch
	own := slices.Clone(in.Journals)
	for i, j := range own {
		own[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			if err != nil {
				w.t.Fatal(err)
			}
			return ref.Stream.Epoch != epoch
		})
	}
	in.Journals = own
	v := journalView(w.t, w.authority, in)
	p := origintxn.Prefix{Cut: v.Cut}
	for _, s := range v.Streams {
		ref, err := record.NormalReference(s.Frames[len(s.Frames)-1])
		if err != nil {
			w.t.Fatal(err)
		}
		p.Sources = append(p.Sources, record.SourceCut{Stream: s.Stream, Anchor: s.Anchor, Through: ref.Sequence, Last: &ref})
	}
	running, err := before.Running(own, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	running.OwnWrites, running.OthersWrites = true, true
	r, err := origintxn.RecoverPrefix(running, p)
	if err != nil {
		w.t.Fatal(err)
	}
	facts, err := r.StartFacts(p.Cut, []record.MixedImage{{Volume: w.authority.Volumes[0].Volume, SHA256: record.Hash{1}}})
	if err != nil {
		w.t.Fatal(err)
	}
	return facts
}

// A's power goes at each sync of its own store, while it hands on what it began from. The next
// authority begins all the same. Before one serves, the evidence is on both disks, and each of
// them alone proves the same checkpoint of the authority that runs.
func TestLivesThatHandOnTheirTakeovers(t *testing.T) {
	cuts := 0
	for at := 1; ; at++ {
		w := newPowerWorld(t, 641, vfs.Lose)
		d := newTakeoverDisks(w)
		first := 0
		d.before = func(role int) (keepstore.Backend, error) {
			if role == roleB || first == 0 {
				return d.disks[role], nil
			}
			return &power{Simulator: d.disks[roleA], at: first, each: func(n int) {
				if n == first {
					w.power[roleA].cut()
				}
			}}, nil
		}
		if !w.begin() || !w.work(1) {
			t.Fatal("dark")
		}
		w.cut(false)
		first = at
		on := w.begin()
		first = 0
		if !on {
			cuts++
			d.disks[roleA].Crash()
			if _, ok := d.has(roleB, w.authority); !ok {
				t.Fatalf("cut %d: A wrote to its own disk before B had it", at)
			}
			w.lineage = w.lineage[:len(w.lineage)-1]
			if err := w.nodes[roleB].r.Install(w.authority); err != nil {
				t.Fatal(err)
			}
			w.lineage = append(w.lineage, w.authority)
			w.cut(true)
			if !w.begin() {
				t.Fatal("dark")
			}
		}
		if !w.work(2) {
			t.Fatal("dark")
		}
		a, okA := d.has(roleA, w.authority)
		b, okB := d.has(roleB, w.authority)
		if !okA || !okB || !reflect.DeepEqual(a, b) {
			t.Fatalf("cut %d: A serves, and its evidence is on A's disk: %v, on B's: %v", at, okA, okB)
		}
		if x, y := w.proves(a), w.proves(b); !reflect.DeepEqual(x, y) || len(x.Answers) == 0 {
			t.Fatalf("cut %d: two nodes prove other checkpoints", at)
		}
		w.cut(true)
		w.finish()
		if on {
			break
		}
	}
	if cuts == 0 {
		t.Fatal("no life in which A was cut")
	}
}

// B's disk got it and A's did not, and A lives. What the first try kept as copies is evidence by
// now, so a set that is read anew would be another one. The second try begins from the first set.
func TestASecondTryBeginsFromWhatTheFirstOneKept(t *testing.T) {
	w := newPowerWorld(t, 642, vfs.Lose)
	d := newTakeoverDisks(w)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	w.cut(false)
	full := keepstore.ErrFull
	d.before = func(role int) (keepstore.Backend, error) {
		if role == roleA {
			return nil, full
		}
		return d.disks[role], nil
	}
	w.lineage = append(w.lineage, w.authority)
	if err := w.nodes[roleA].r.Install(w.authority); !errors.Is(err, full) || !strings.Contains(err.Error(), "more room") {
		t.Fatalf("A serves without its evidence on its disk: %v", err)
	}
	w.lineage = w.lineage[:len(w.lineage)-1]
	d.before = nil
	kept, ok := d.has(roleB, w.authority)
	if _, onA := d.has(roleA, w.authority); !ok || onA {
		t.Fatalf("on B's disk: %v, on A's: %v", ok, onA)
	}
	e, err := w.evidence(t.Context(), w.authority)
	if err != nil {
		t.Fatal(err)
	}
	a := w.nodes[roleA].r.roles
	limits := a.cfg.Journals.(*SharedJournals).limits
	_, _, base, err := a.captured(t.Context(), w.lineage[0])
	if err != nil {
		t.Fatal(err)
	}
	now, highest, _, err := a.runInput(t.Context(), limits, w.authority, e, base, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := origintxn.TakeoverOf(now); err != nil || reflect.DeepEqual(again, kept) {
		t.Fatalf("what is read now is the same set, so this shows nothing: %v", err)
	}
	in, _, serials, taken, err := a.takenOver(t.Context(), w.authority, e, base)
	if err != nil || !taken || !reflect.DeepEqual(serials, highest) || len(in.Equivalents) == len(now.Equivalents) {
		t.Fatalf("%v %v: serials %v, read from the disks %v", taken, err, serials, highest)
	}
	if _, _, _, _, err := a.takenOver(t.Context(), w.authority, e, record.Hash{1}); !errors.Is(err, fsapi.Stale) {
		t.Errorf("over another first baseline: %v", err)
	}
	less := e
	less.Predecessors = nil
	if _, _, _, _, err := a.takenOver(t.Context(), w.authority, less, base); !errors.Is(err, fsapi.Stale) {
		t.Errorf("for another list of authorities: %v", err)
	}

	if !w.begin() || !w.work(2) {
		t.Fatal("dark")
	}
	if got, ok := d.has(roleA, w.authority); !ok || !reflect.DeepEqual(got, kept) {
		t.Fatalf("A's disk has another set: %v", ok)
	}
	w.cut(true)
	w.finish()
}

// A set may not be kept while one of the authorities before could still be installed here: the
// next try would take it for the whole history (Replication.mayKeep).
func TestNothingIsHandedOnBehindANewerInstall(t *testing.T) {
	w := newPowerWorld(t, 643, vfs.Lose)
	d := newTakeoverDisks(w)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	w.cut(true)
	e := runEvidence{Takeovers: d}
	old := errors.New("installed since")
	if err := (endedFirst{e.Takeovers, func() error { return old }}).Keep(t.Context(), origintxn.Takeover{}); !errors.Is(err, old) || d.keeps != 0 {
		t.Fatalf("%v, %d keeps", err, d.keeps)
	}
	if !w.begin() || d.keeps != 1 {
		t.Fatalf("%d keeps", d.keeps)
	}
	hash, err := record.NormalAuthorityHash(w.lineage[0])
	if err != nil || !w.nodes[roleA].r.ended[hash] {
		t.Fatalf("the authority before has not ended on A: %v", err)
	}
	if _, ok := d.has(roleA, w.lineage[0]); ok {
		t.Fatal("the first authority took over from nobody")
	}
}

// What a disk saw selected counts too, though no frame of the evidence has it.
func TestTheHighestSerialOfHandedOnEvidence(t *testing.T) {
	got, err := serialsOf(origintxn.RecoverInput{Witnesses: []origintxn.Witness{
		{Authority: record.Hash{1}, Disk: selection.Disk{Selected: 4}}, {Authority: record.Hash{1}, Disk: selection.Disk{Selected: 9}}, {Authority: record.Hash{2}, Disk: selection.Disk{Selected: 2}},
	}})
	if err != nil || !reflect.DeepEqual(got, map[record.Hash]uint64{{1}: 9, {2}: 2}) {
		t.Fatalf("%v %v", got, err)
	}
}
