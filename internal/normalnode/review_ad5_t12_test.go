package normalnode

// Attacks of the review of T12, first part (docs/reviews/REVIEW-ad5-t12.md).

import (
	"encoding/hex"
	"errors"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The look of I4 asks for the successor's file alone. What a start chooses from is that file and the installed one beside it: if that is
// gone or damaged since I3, no start can choose the successor, and I4 has no way back.
func TestReviewT12TheLookOfI4SeesTheInstalledFile(t *testing.T) {
	for name, harm := range map[string]func(string) error{
		"gone":    os.Remove,
		"damaged": func(name string) error { return os.WriteFile(name, []byte("not an authority"), 0o600) },
	} {
		b := newBeside(t)
		next := nextPair(b.old, 2)
		b.store(next)
		if err := harm(b.name); err != nil {
			t.Fatal(err)
		}
		_, chooses := b.process().Choose(t.Context(), activationOf(t, next, b.old))
		if chooses == nil {
			t.Fatal(name, "a start chooses it")
		}
		if ok, err := b.process().Stored(ptHash(t, next)); ok && err == nil {
			t.Errorf("%s: I4 would go on, and no start here can choose the successor: %v", name, chooses)
		}
	}
}

// A comes back behind I4 with its first authority and nothing beside it: only B and C had I3. It chooses nothing, with etcd and without. The
// authority of a second takeover that is brought to it later has a lineage that A does not know: that is an end for a person.
func TestReviewT12AComesBackBehindTheActivation(t *testing.T) {
	b := newBeside(t)
	next := nextPair(b.old, 2)
	last := nextPair(next, 3)
	last.OwnerPartner = record.Launch{Node: b.old.Sequencer.Node, Incarnation: id(21)}
	if _, err := b.process().Choose(t.Context(), activationOf(t, next, b.old)); !errors.Is(err, ErrSuccessorAbsent) {
		t.Errorf("etcd names the successor: %v", err)
	}
	if _, err := b.process().Choose(t.Context(), nil); !errors.Is(err, ErrActivationUnread) {
		t.Errorf("etcd does not answer: %v", err)
	}
	if _, err := b.process().Choose(t.Context(), activationOf(t, last, next)); !errors.Is(err, ErrSuccessorAbsent) {
		t.Errorf("etcd names the one behind the successor: %v", err)
	}
	raw, err := record.EncodeNormalAuthority(last)
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, b.path(last), string(raw), 0o600)
	if _, err := b.process().Choose(t.Context(), activationOf(t, last, next)); !errors.Is(err, ErrNotSuccessor) {
		t.Errorf("the authority of the second takeover is brought: %v", err)
	}
}

// The way in which a launch of today comes back under the old authority: it wants etcd to name exactly that one, in the activation and
// in the grant. Neither half of what I4 writes lets it in, nor an etcd that does not answer.
func TestReviewT12NoStartUnderTheOldAuthority(t *testing.T) {
	good := reviewOrderedWorld(t, true)
	if err := good.check(t, t.Context()); err != nil {
		t.Fatal(err)
	}
	next := nextPair(good.a, good.a.Volumes[0].Epoch+1)
	next.OwnerPartner = record.Launch{Node: good.origin, Incarnation: id(98)}
	h := ptHash(t, next)
	grant := func(w reviewGrantWorld) {
		g := &w.reader.grant.Grant
		g.Owner, g.Incarnation = next.Sequencer.Node, next.Sequencer.Incarnation
		g.History.Epoch, g.History.Configuration = next.Volumes[0].Epoch, next.Volumes[0].Configuration
	}
	activation := func(w reviewGrantWorld) {
		x := &w.reader.record.Activation
		x.Authority, x.Sequencer, x.Partner = hex.EncodeToString(h[:]), coord.Launch(next.Sequencer), coord.Launch(next.OwnerPartner)
		x.Lineage = []string{hex.EncodeToString(good.hash[:])}
	}
	for name, do := range map[string]func(reviewGrantWorld){
		"what I4 writes":   func(w reviewGrantWorld) { grant(w); activation(w) },
		"the grant alone":  grant,
		"etcd is not here": func(w reviewGrantWorld) { w.reader.failure = coord.ErrUnavailable },
	} {
		w := reviewOrderedWorld(t, true)
		do(w)
		err := w.check(t, t.Context())
		if err == nil {
			t.Errorf("%s: it goes on under the old authority", name)
		}
		t.Log(name, err)
	}
}

// authority-replace, which is switched off, beside a stored successor: it takes the place of the file that the successor follows, in the epoch that
// a takeover may have activated already.
func TestReviewT12ReplaceBesideAStoredSuccessor(t *testing.T) {
	b := newBeside(t)
	next := nextPair(b.old, 2)
	b.store(next)
	other := b.old
	other.ManifestVersion++
	other.OwnerPartner.Incarnation = id(97)
	other.Volumes = append([]record.NormalVolume(nil), b.old.Volumes...)
	for i := range other.Volumes {
		other.Volumes[i].Epoch++
	}
	_, err := ReplaceAuthorityFile(b.name, ptHash(t, b.old), other)
	if err == nil {
		_, chooses := b.process().Choose(t.Context(), activationOf(t, next, b.old))
		t.Errorf("another authority of epoch 2 was put in the place of the first one beside a stored successor of epoch 2; with that one active a start says: %v", chooses)
	} else {
		t.Log(err)
	}
}
