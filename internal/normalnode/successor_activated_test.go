package normalnode

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// sawActive is what activationOf gives, as a node sees it.
func sawActive(t *testing.T, a, before record.NormalAuthority, revision uint64) record.SeenActivation {
	t.Helper()
	return record.SeenActivation{Attempt: id(70), Authority: ptHash(t, a), Manifest: record.Hash{2}, Revision: revision, Sequencer: a.Sequencer, Partner: a.OwnerPartner, Lineage: []record.Hash{ptHash(t, before)}}
}

// secondPair is behind next, with a new launch of the A of old as its partner.
func secondPair(old, next record.NormalAuthority) record.NormalAuthority {
	last := nextPair(next, 3)
	last.OwnerPartner = record.Launch{Node: old.Sequencer.Node, Incarnation: id(21)}
	return last
}

func (b *besideFiles) kept() (record.SeenActivation, bool) {
	b.t.Helper()
	x, ok, err := b.process().KeptActivation()
	if err != nil {
		b.t.Fatal(err)
	}
	return x, ok
}

// The process ends around each sync and the rename, with a power cut or without: what is there is whole or not there, what was answered
// stays, and the repeat ends in the same state.
func TestKeepActivationEndsAnywhere(t *testing.T) {
	for _, cut := range []string{"process only", "names lost", "names kept"} {
		for at := 1; ; at++ {
			b := newBeside(t)
			next := nextPair(b.old, 2)
			b.store(next)
			x := sawActive(t, next, b.old, 7)
			keep := func() error { _, err := b.process().KeepActivation(x); return err }
			done, err := b.disk.until(at, keep)
			if err != nil {
				t.Fatal(cut, at, err)
			}
			if cut != "process only" {
				b.disk.powerCut(cut == "names kept")
			}
			got, ok := b.kept()
			if done && !ok || ok && !reflect.DeepEqual(got, x) {
				t.Fatalf("%s, end at %d: %+v %v", cut, at, got, ok)
			}
			if ok { // whoever reads it can rely on it
				if b.disk.powerCut(false); !reflect.DeepEqual(justKept(b.kept()), x) {
					t.Fatalf("%s, end at %d: it was read, and is gone after the power cut", cut, at)
				}
			}
			if err := keep(); err != nil {
				t.Fatal(cut, at, err)
			}
			b.disk.powerCut(false)
			if got, ok := b.kept(); !ok || !reflect.DeepEqual(got, x) || len(b.entries()) != 3 {
				t.Fatalf("%s, end at %d, after the repeat: %+v %v", cut, at, got, b.entries())
			}
			b.oldUntouched()
			if done {
				if at < 12 {
					t.Fatalf("only %d steps", at-1)
				}
				break
			}
		}
	}
}

func justKept(x record.SeenActivation, _ bool) record.SeenActivation { return x }

// A second takeover puts its own in the place of the first, and the lineage goes back to the installed authority. At each end of the
// process one of the two is there, whole.
func TestKeepActivationOfASecondTakeover(t *testing.T) {
	for at := 1; ; at++ {
		b := newBeside(t)
		one := nextPair(b.old, 2)
		two := secondPair(b.old, one)
		x, y := sawActive(t, one, b.old, 7), sawActive(t, two, one, 9)
		y.Attempt = id(71)
		b.store(one)
		if _, err := b.process().KeepActivation(x); err != nil {
			t.Fatal(err)
		}
		if err := b.process().Store(two, []record.Hash{ptHash(t, one)}); err != nil {
			t.Fatal(err)
		}
		want := y
		want.Lineage = []record.Hash{ptHash(t, one), ptHash(t, b.old)}
		done, err := b.disk.until(at, func() error { _, err := b.process().KeepActivation(y); return err })
		if err != nil {
			t.Fatal(at, err)
		}
		b.disk.powerCut(at%2 == 0)
		got, ok := b.kept()
		if !ok || !reflect.DeepEqual(got, want) && (done || !reflect.DeepEqual(got, x)) {
			t.Fatalf("end at %d: %+v %v", at, got, ok)
		}
		if kept, err := b.process().KeepActivation(y); err != nil || !reflect.DeepEqual(kept, want) {
			t.Fatal(at, kept, err)
		}
		if _, err := b.process().KeepActivation(x); !errors.Is(err, ErrOtherActivation) {
			t.Fatalf("the first one again, behind the second: %v", err)
		}
		if done {
			return
		}
	}
}

func TestKeepActivationRefuses(t *testing.T) {
	b := newBeside(t)
	next, other := nextPair(b.old, 2), nextPair(b.old, 3)
	x := sawActive(t, next, b.old, 7)
	if _, err := b.process().KeepActivation(x); !errors.Is(err, ErrSuccessorAbsent) {
		t.Fatalf("without the successor: %v", err)
	}
	b.store(next)
	b.store(other)
	stray := x
	stray.Lineage = []record.Hash{{9}}
	if _, err := b.process().KeepActivation(stray); !errors.Is(err, ErrOtherActivation) {
		t.Fatalf("in place of an authority that is not here: %v", err)
	}
	if _, ok := b.kept(); ok {
		t.Fatal("something was kept")
	}
	if _, err := b.process().KeepActivation(x); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*record.SeenActivation){
		"a second successor of the same authority": func(x *record.SeenActivation) { *x = sawActive(t, other, b.old, 9) },
		"another attempt":                          func(x *record.SeenActivation) { x.Attempt = id(71) },
		"another revision":                         func(x *record.SeenActivation) { x.Revision = 8 },
		"another manifest":                         func(x *record.SeenActivation) { x.Manifest[0]++ },
		"another launch":                           func(x *record.SeenActivation) { x.Sequencer.Incarnation = id(99) },
	} {
		bad := x
		edit(&bad)
		if _, err := b.process().KeepActivation(bad); !errors.Is(err, ErrOtherActivation) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, _ := b.kept(); !reflect.DeepEqual(got, x) {
		t.Fatalf("%+v", got)
	}
}

// Damage is never "none": nothing is kept over it, and nothing is chosen beside it, whatever etcd says.
func TestADamagedKeptActivation(t *testing.T) {
	for name, harm := range map[string]func(path string) error{
		"empty":     func(p string) error { return os.WriteFile(p, nil, 0o600) },
		"cut short": func(p string) error { return os.Truncate(p, 40) },
		"one bit": func(p string) error {
			raw, err := os.ReadFile(p)
			raw[20] ^= 1
			return errors.Join(err, os.WriteFile(p, raw, 0o600))
		},
		"readable for all": func(p string) error { return os.Chmod(p, 0o644) },
		"a link":           func(p string) error { return errors.Join(os.Rename(p, p+".x"), os.Symlink(p+".x", p)) },
	} {
		b := newBeside(t)
		next := nextPair(b.old, 2)
		b.store(next)
		x := sawActive(t, next, b.old, 7)
		s, err := NewSuccessorFiles(b.name, id(2)) // the system's own disk
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepActivation(x); err != nil {
			t.Fatal(err)
		}
		if err := harm(b.name + activationSuffix); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.KeptActivation(); ok || !errors.Is(err, ErrActivationFile) {
			t.Errorf("%s: read as %t, %v", name, ok, err)
		}
		if _, err := s.KeepActivation(x); !errors.Is(err, ErrActivationFile) {
			t.Errorf("%s: kept over it: %v", name, err)
		}
		for _, etcd := range []*etcdHolds{activationOf(t, next, b.old), activationOf(t, b.old)} {
			if _, err := s.Choose(t.Context(), etcd); !errors.Is(err, ErrActivationFile) {
				t.Errorf("%s: a start chooses: %v", name, err)
			}
		}
	}
}

// etcd was set back behind I4. What it has now is not what this node saw, and a start takes neither authority.
func TestChooseWithAnEtcdThatWasSetBack(t *testing.T) {
	b := newBeside(t)
	next, other := nextPair(b.old, 2), nextPair(b.old, 3)
	b.store(next)
	b.store(other)
	if _, err := b.process().KeepActivation(sawActive(t, next, b.old, 7)); err != nil {
		t.Fatal(err)
	}
	if c, err := b.process().Choose(t.Context(), activationOf(t, next, b.old)); err != nil || !c.Successor {
		t.Fatal(c, err)
	}
	for name, etcd := range map[string]*etcdHolds{"the old authority": activationOf(t, b.old), "another successor": activationOf(t, other, b.old)} {
		if _, err := b.process().Choose(t.Context(), etcd); !errors.Is(err, ErrActivationLost) {
			t.Errorf("%s: %v", name, err)
		}
	}
	last := secondPair(b.old, next)
	if err := b.process().Store(last, []record.Hash{ptHash(t, next)}); err != nil {
		t.Fatal(err)
	}
	later := activationOf(t, last, next)
	for v, r := range later.records {
		r.Activation.Attempt = id(71)
		later.records[v] = r
	}
	if c, err := b.process().Choose(t.Context(), later); err != nil || c.Hash != ptHash(t, last) {
		t.Fatalf("one behind it: %v", err)
	}
}

// authority-replace leaves everything as it is beside what a takeover left, damaged or not.
func TestReplaceBesideWhatATakeoverLeft(t *testing.T) {
	for _, suffix := range []string{activationSuffix, successorInfix + strings.Repeat("a", 64)} {
		b := newBeside(t)
		writeRaw(t, b.name+suffix, "damaged", 0o600)
		before, other := b.entries(), nextPair(b.old, b.old.Volumes[0].Epoch+1)
		other.Sequencer, other.OwnerPartner = b.old.Sequencer, record.Launch{Node: b.old.OwnerPartner.Node, Incarnation: id(97)}
		if _, err := ReplaceAuthorityFile(b.name, ptHash(t, b.old), other); !errors.Is(err, ErrSuccessorBeside) {
			t.Fatal(suffix, err)
		}
		if b.oldUntouched(); !slices.Equal(before, b.entries()) {
			t.Fatal(b.entries())
		}
	}
}
