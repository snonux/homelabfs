package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Independent review of rebuildReplica: guards that no test of the change holds.

// askedHistory gives what the inner history gives, and lets a test ask match
// about a frame that this history does not have.
type askedHistory struct {
	*replicaHistory
	ask func(found record.NormalRecord, match func(record.NormalRecord) bool)
}

func (h askedHistory) After(ref record.NormalRef, match func(record.NormalRecord) bool) ([]byte, bool) {
	raw, ok := h.replicaHistory.After(ref, match)
	if ok {
		f, err := record.DecodeNormal(raw)
		if err != nil {
			return nil, false
		}
		h.ask(f, match)
	}
	return raw, ok
}

// Behind a choice may stand results of other slots, and behind A's receipt of
// the choice those of other phases, targets and slots. None may be taken.
func TestReviewRebuildTakesOnlyTheSlotsOwnFrames(t *testing.T) {
	w := reviewRebuildWorld(t, 6980)
	w.writes(roleC, "after1")
	w.meets()
	w.catchesUp()
	h, err := newReplicaHistory(t.Context(), w.c.round.receiver.Copy, w.c.round.own, nil)
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	refuse := func(f record.NormalRecord, what string, match func(record.NormalRecord) bool, payload any) {
		asked++
		f.Payload = payload
		if match(f) {
			t.Errorf("took %s", what)
		}
	}
	probe := askedHistory{h, func(f record.NormalRecord, match func(record.NormalRecord) bool) {
		switch p := f.Payload.(type) {
		case record.NormalResult:
			grant, cut := p, p
			grant.Grant.Sequence++
			cut.Selected.Certificate.SHA256[0] ^= 1
			refuse(f, "the result of another grant", match, grant)
			refuse(f, "a result for another certificate", match, cut)
			refuse(f, "a choice", match, record.OriginChoice{Grant: p.Grant})
		case record.MemoryAcceptance:
			grant, phase, target := p, p, p
			grant.Grant.Sequence++
			phase.Phase = 2
			target.Target.SHA256[0] ^= 1
			refuse(f, "a receipt for another grant", match, grant)
			refuse(f, "a receipt of the choice", match, phase)
			refuse(f, "a receipt of another result", match, target)
		}
	}}
	claims := w.everyClaim()
	suffix, err := fsservice.ReplicaSuffix(claims[2].Evidence.Selected, claims[3].Evidence.Selected, 1, probe)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := suffix.Next(t.Context(), 0, w.closureImage()); err == nil || errors.Is(err, fsapi.Unavailable) {
		// The image is that behind the slot, so the redo refuses it; the frames were found.
		t.Fatal("wanted a refusal of the redo", err)
	}
	if asked != 6 {
		t.Fatalf("%d questions", asked)
	}
}

// A manifest counts only on a READY session of A under the installed
// authority, and two certificates for one slot are refused.
func TestReviewRebuildWhoseWordCounts(t *testing.T) {
	w := reviewRebuildWorld(t, 6981)
	w.writes(roleC, "after1")
	w.meets()
	b := w.b
	told, err := b.toldPublished(b.hash)
	if err != nil || told == nil || told.Slot.Serial != 4 {
		t.Fatal(told, err)
	}
	other := b.hash
	other[0] ^= 1
	if _, err := b.toldPublished(other); !errors.Is(err, ErrNotReady) {
		t.Error("another authority:", err)
	}
	var a *session
	for _, s := range b.sessions {
		if s.peer == w.authority.Sequencer {
			a = s
		}
	}
	a.ready = false
	if _, err := b.toldPublished(b.hash); !errors.Is(err, ErrNotReady) {
		t.Error("a session that is not READY:", err)
	}
	a.ready = true
	c, err := record.DecodeControl(a.remote)
	if err != nil {
		t.Fatal(err)
	}
	m := c.Payload.(record.SessionManifest)
	foreign := *m.Visible
	foreign.Slot.Authority[0] ^= 1
	m.Selected, m.Visible = &foreign, &foreign
	c.Payload = m
	if a.remote, err = record.EncodeControl(c); err != nil {
		t.Fatal(err)
	}
	if _, err := b.toldPublished(b.hash); !errors.Is(err, fsapi.Stale) {
		t.Error("a cut of another authority:", err)
	}
	twin := *told
	twin.Certificate.SHA256[0] ^= 1
	if _, err := laterCut(told, &twin); !errors.Is(err, fsapi.Stale) {
		t.Error("two certificates for one slot:", err)
	}
}

// A sealed B still gives the receipts of the slots that it holds and of those
// that it released.
func TestReviewRebuildReceiptsOfASealedB(t *testing.T) {
	w := newReleasedWorld(t, 6982)
	b := w.nodes[roleB].r
	if s := w.asks("own1").status(); !effect(s) {
		t.Fatal(s)
	}
	w.release()
	if s := w.asks("own2").status(); !effect(s) {
		t.Fatal(s)
	}
	if n := len(b.receiptsGiven(b.hash)); n != 6 {
		t.Fatalf("%d receipts before the seal, want 6", n)
	}
	if _, err := b.roles.partners.Seal(b.hash); err != nil {
		t.Fatal(err)
	}
	if n := len(b.receiptsGiven(b.hash)); n != 6 {
		t.Fatalf("%d receipts behind the seal, want 6", n)
	}
}
