package normalnode

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// bases are the hashes that have a base beside the authority file.
func (b *besideFiles) bases() (all []record.Hash) {
	b.t.Helper()
	for _, name := range b.entries() {
		if strings.Contains(name, baseInfix) {
			hash, ok := hashOfName(name)
			if !ok {
				b.t.Fatal(name)
			}
			all = append(all, hash)
		}
	}
	return all
}

func (b *besideFiles) base(a record.NormalAuthority) record.Hash {
	b.t.Helper()
	hash := ptHash(b.t, a)
	writeRaw(b.t, b.process().BasePath(hash), "a base", 0o600)
	return hash
}

// next follows before in that epoch, always with the pair of the first takeover.
func (b *besideFiles) next(before record.NormalAuthority, epoch uint64) record.NormalAuthority {
	a := nextPair(b.old, epoch)
	a.ManifestVersion = before.ManifestVersion + 1
	return a
}

// life is a volume with takeovers, one behind the other, each with an attempt before it that ended between I3 and I4.
func (b *besideFiles) life(takeovers int, each func(now, before record.NormalAuthority)) (now record.NormalAuthority) {
	b.t.Helper()
	now = b.old
	for i := range takeovers {
		s := b.process()
		if err := s.Room(); err != nil {
			b.t.Fatalf("takeover %d: %v", i+1, err)
		}
		before, preds := now, []record.Hash{ptHash(b.t, now)}
		ended, next := b.next(before, uint64(2*i+2)), b.next(before, uint64(2*i+3))
		for _, a := range []record.NormalAuthority{ended, next} {
			if err := s.Store(a, preds); err != nil {
				b.t.Fatalf("takeover %d: %v", i+1, err)
			}
			b.base(a)
		}
		if _, err := s.KeepActivation(sawActive(b.t, next, before, uint64(i+7))); err != nil {
			b.t.Fatalf("takeover %d: %v", i+1, err)
		}
		now = next
		if each != nil {
			each(now, before)
		}
	}
	return now
}

// However many takeovers a volume has, the next one finds room, and only two bases are there. Each node starts from what is left.
func TestManyTakeoversLeaveRoom(t *testing.T) {
	b := newBeside(t)
	const takeovers = 70 // above the 16 files and the 64 authorities that were the end before
	b.life(takeovers, func(now, before record.NormalAuthority) {
		names, err := b.process().dropBases(ptHash(t, now))
		want := []record.Hash{ptHash(t, now)}
		if before.Volumes[0].Epoch > b.old.Volumes[0].Epoch {
			want = append(want, ptHash(t, before))
		}
		got := b.bases()
		sortHashes(got)
		sortHashes(want)
		if err != nil || len(names) == 0 || !slices.Equal(got, want) {
			t.Fatalf("epoch %d: %v, %d went, bases %x", now.Volumes[0].Epoch, err, len(names), got)
		}
		if c, err := b.process().Choose(t.Context(), activationOf(t, now, before)); err != nil || c.Hash != ptHash(t, now) || !c.Successor {
			t.Fatalf("epoch %d: %+v, %v", now.Volumes[0].Epoch, c, err)
		}
	})
	if x, ok := b.kept(); !ok || len(x.Lineage) != takeovers {
		t.Fatal(len(x.Lineage))
	}
	b.oldUntouched()
}

func sortHashes(all []record.Hash) {
	slices.SortFunc(all, func(x, y record.Hash) int { return slices.Compare(x[:], y[:]) })
}

// What an attempt stored that can still end well counts, and keeps its base: also one that etcd activated and this node has not heard of.
func TestWhatCanStillBeActivatedStays(t *testing.T) {
	b := newBeside(t)
	now := b.life(2, nil)
	hash, preds := ptHash(t, now), []record.Hash{ptHash(t, now)}
	var open []record.Hash
	for i := range uint64(maxSuccessorFiles) {
		if err := b.process().Room(); err != nil {
			t.Fatal(i, err)
		}
		a := b.next(now, 20+i)
		if err := b.process().Store(a, preds); err != nil {
			t.Fatal(i, err)
		}
		open = append(open, b.base(a))
	}
	if err := b.process().Room(); !errors.Is(err, ErrSuccessorRoom) {
		t.Fatal(err)
	}
	if names, err := b.process().dropBases(hash); err != nil || len(names) != 2 {
		t.Fatal(names, err)
	}
	got := b.bases()
	for _, h := range open {
		if !slices.Contains(got, h) {
			t.Fatalf("the base of %x went", h[:6])
		}
	}
}

// Nothing goes that this disk cannot tell: without a kept activation, under another authority than it names, and with one that is damaged; and no base
// without its authority, beside a damaged one, or of the first authority of a rollback.
func TestNoBaseGoesThatNobodyKnows(t *testing.T) {
	b := newBeside(t)
	first := nextPair(b.old, 2)
	b.store(first)
	b.base(first)
	none := func(what string, installed record.Hash) {
		t.Helper()
		before := b.entries()
		if names, _ := b.process().dropBases(installed); len(names) != 0 || !slices.Equal(before, b.entries()) {
			t.Fatalf("%s: %v went", what, names)
		}
	}
	none("no activation is kept", ptHash(t, b.old))
	none("no activation is kept", ptHash(t, first))

	b = newBeside(t)
	now := b.life(3, nil)
	hash := ptHash(t, now)
	none("the one before is installed", b.justKept().Lineage[0])
	path := b.name + activationSuffix
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, path, string(raw[:len(raw)-1]), 0o600)
	none("a damaged activation", hash)
	if _, err := b.process().dropBases(hash); !errors.Is(err, ErrActivationFile) {
		t.Fatal(err)
	}
	writeRaw(t, path, string(raw), 0o600)

	stranger := nextPair(b.old, 1)
	stranger.RecoveryGeneration = id(99)
	lost, damaged := b.base(nextPair(b.old, 1)), b.base(stranger)
	writeRaw(t, b.process().path(damaged), "no authority", 0o600)
	other := nextPair(b.old, 1)
	other.RecoveryGeneration = id(98)
	foreign := b.base(other)
	text, err := record.EncodeNormalAuthority(other)
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, b.process().path(foreign), string(text), 0o600)
	names, err := b.process().dropBases(hash)
	got := b.bases()
	if err != nil || len(names) != 4 || !slices.Contains(got, lost) || !slices.Contains(got, damaged) || !slices.Contains(got, foreign) || len(got) != 5 {
		t.Fatalf("%v, %d went, %x", err, len(names), got)
	}
}

func (b *besideFiles) justKept() record.SeenActivation {
	x, _ := b.kept()
	return x
}

// At the end of the line the next takeover is refused before it stops a node, and not behind I4.
func TestTheLineOfAuthoritiesIsFull(t *testing.T) {
	b := newBeside(t)
	now := b.life(1, nil)
	x := b.justKept()
	for i := len(x.Lineage); i < record.MaxSeenLineage; i++ {
		x.Lineage = append(x.Lineage, record.Hash{0xee, byte(i >> 8), byte(i)})
	}
	raw, err := record.EncodeSeenActivation(x)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.process().writeActivation(raw); err != nil {
		t.Fatal(err)
	}
	if err := b.process().Room(); !errors.Is(err, ErrSuccessorRoom) || !strings.Contains(err.Error(), "takes no more") {
		t.Fatal(err)
	}
	if err := b.process().Store(b.next(now, 9), []record.Hash{x.Authority}); !errors.Is(err, ErrSuccessorRoom) {
		t.Fatal(err)
	}
	x.Lineage = append(x.Lineage, record.Hash{0xef})
	if _, err := record.EncodeSeenActivation(x); err == nil {
		t.Fatal("one more was taken")
	}
}
