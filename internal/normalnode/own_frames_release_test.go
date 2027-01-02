package normalnode

import (
	"bytes"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// The release of a trim stands between the frames of the writes like a receiver checkpoint. Until 2027-01-01 only a delivery brought it, so a node that
// was lost within about a second of a trim left a gap in A's copy that nothing filled, and A could not give that node up for good
// (docs/spec/Takeover/25-a-third-node-given-up.md).

func releaseAt(t *testing.T, own record.OriginStream, of record.Launch, sequence uint64, last record.NormalRef) []byte {
	t.Helper()
	floors := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range floors {
		floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	frame, err := record.EncodeNormal(record.NormalRecord{Stream: own, Sequence: sequence, Operation: record.UUID{0x71, byte(sequence), 6: 0x40, 8: 0x80}, Creator: of,
		Payload: record.SourceRelease{Authority: record.Hash{1}, Stream: last.Stream, Through: last.Sequence, Last: last, Seal: record.Hash{2}, Checkpoint: record.Hash{3}, Lease: of.Incarnation, Floors: floors}})
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

// releases has B write a release of its copy of C's stream.
func (p *tellingPair) releases(sequence uint64) []byte {
	p.w.t.Helper()
	last, err := record.NormalReference(p.frame(p.stream(roleC, "c"), roleC, 1))
	if err != nil {
		p.w.t.Fatal(err)
	}
	frame := releaseAt(p.w.t, p.stream(roleB, "own"), p.w.nodes[roleB].launch, sequence, last)
	ref, err := record.NormalReference(frame)
	if err != nil {
		p.w.t.Fatal(err)
	}
	p.tr[roleB].own.wrote(ref, frame)
	return frame
}

// keeps wants C to keep exactly these frames of B's journal.
func (p *tellingPair) keeps(want ...uint64) {
	p.w.t.Helper()
	p.await("the frames of B", func() bool {
		var kept []uint64
		_ = p.tr[roleC].kept.each(p.stream(roleB, "own"), func(ref record.NormalRef, _ []byte) error {
			kept = append(kept, ref.Sequence)
			return nil
		})
		slices.Sort(kept)
		return slices.Equal(kept, want)
	})
}

// A release goes before the DURABLE, in its place among the checkpoints. It says nothing of a copy, so what C knows of B's copies stays.
func TestAReleaseGoesBeforeADurable(t *testing.T) {
	p := newTellingPair(t, 9111, 2)
	b, table := p.tr[roleB], p.tr[roleC].table
	b.tellBefore(t.Context(), p.link())
	p.keeps(2, 3)
	confirmed := func() (uint64, []byte) {
		by, of := p.w.nodes[roleB].launch, p.stream(roleC, "c")
		return table.durable(by, of), table.checkpoint(by, of)
	}
	through, frame := confirmed()
	p.releases(4)
	b.tellBefore(t.Context(), p.link())
	b.tellBefore(t.Context(), p.link())
	p.keeps(2, 3, 4)
	if now, same := confirmed(); now != through || !bytes.Equal(same, frame) {
		t.Errorf("C's word of B's copy went from %d to %d", through, now)
	}
	if !p.w.nodes[roleB].r.SessionReady(p.session) {
		t.Fatal("the session ended")
	}
}

// A build that does not know a release as PROGRESS ends the session over it. It gets one release in so many sessions and then no more, and what
// stands behind it goes all the same.
func TestAReleaseThatEndsSessionsIsLeftOut(t *testing.T) {
	p := newTellingPair(t, 9112, 2)
	p.releases(4)
	d := p.tr[roleB].toldTo(p.w.nodes[roleC].launch.Node)
	d.mu.Lock() // the bulk connection of the other node asks beside this
	d.on(p.link())
	d.writes(p.stream(roleB, "own"))
	for range releaseTries {
		if !d.triesRelease(4) {
			t.Error("left out too early")
		}
	}
	d.mu.Unlock()
	p.releases(5)
	p.tr[roleB].tellBefore(t.Context(), p.link())
	p.keeps(2, 3, 5)
}

// Only the writer of a journal can bring its release, and nothing else passes for one.
func TestWhatPassesForARelease(t *testing.T) {
	p := newTellingPair(t, 9113, 1)
	b, c := p.w.nodes[roleB].launch, p.w.nodes[roleC].launch
	release := p.releases(3)
	for what, x := range map[string]struct {
		from  record.Launch
		frame []byte
		want  bool
	}{
		"its own":                     {b, release, true},
		"of another node":             {c, release, false},
		"a checkpoint":                {b, p.cks[0].Frame, false},
		"a release that is cut short": {b, release[:len(release)-1], false},
	} {
		if got := isOnlyKept(x.from, x.frame); got != x.want {
			t.Errorf("%s: %v", what, got)
		}
	}
}

// B is gone right after a trim. A fills its copy of B over the release, and without it the copy stays as it was.
func TestAGapOverARelease(t *testing.T) {
	w := newGapWorld(t, 20521)
	j, err := w.nodes[roleB].r.roles.cfg.Journals.(*SharedJournals).Journal(t.Context(), w.streamOf(roleB))
	if err != nil {
		t.Fatal(err)
	}
	var release []byte
	if err := j.Exclusive(t.Context(), func() error {
		release = releaseAt(t, j.Stream(), w.nodes[roleB].launch, j.Next(), w.covered().Last)
		_, err := j.Append(t.Context(), release)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.more(2)
	w.net.settle()
	w.hears(w.beside...)
	w.stays(w.fill(w.covered()), "is not in A's memory")
	w.hears(release)
	if err := w.fill(w.covered()); err != nil || w.end() != w.covered().Through {
		t.Fatalf("%v, the copy ends at %d of %d", err, w.end(), w.covered().Through)
	}
}

// The receiver of B opens B's journal within a running session, as on a new volume. No manifest names frame 1 then, so it goes before the DURABLE too.
func TestAnOpeningBehindTheSessionGoesBeforeADurable(t *testing.T) {
	p := newTellingPair(t, 9114, 0)
	s, b := p.stream(roleB, "own"), p.w.nodes[roleB].launch
	raw, err := record.EncodeNormal(receiver.OpeningOf(s, b, catchUpLimits))
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	p.tr[roleB].own.wrote(ref, raw)
	p.write(2)
	if _, named := p.carriers[roleC].begins(b.Node); named {
		t.Fatal("the manifest names it")
	}
	p.tr[roleB].tellBefore(t.Context(), p.link())
	p.keeps(1, 2, 3)
}

// Releases among checkpoints, one of them with no try left: each checkpoint comes once, pushes between them or not, and none asks for a new start.
func TestReleasesAmongCheckpoints(t *testing.T) {
	p := newTellingPair(t, 9115, 2)
	b := p.tr[roleB]
	p.releases(4)
	p.cks = append(p.cks, p.cks[1]) // its place
	p.write(1)
	d := b.toldTo(p.w.nodes[roleC].launch.Node)
	d.mu.Lock() // the bulk connection of the other node asks beside this
	d.on(p.link())
	d.writes(p.stream(roleB, "own"))
	d.tries = map[uint64]int{4: releaseTries}
	d.mu.Unlock()
	for range 3 {
		b.tellBefore(t.Context(), p.link())
		b.push(t.Context(), p.cks[len(p.cks)-1:])
	}
	p.keeps(2, 3, 5)
	table := p.tr[roleC].table
	table.mu.Lock()
	defer table.mu.Unlock()
	if e := table.latest[p.w.nodes[roleB].launch][p.stream(roleC, "c")]; e.restart != 0 || e.sequence != 5 {
		t.Fatalf("%+v", e)
	}
}
