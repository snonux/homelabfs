package normalnode

// Attacks of the independent review of "A volume can be taken over more than 16 times, and old bases go" (docs/reviews/REVIEW-ad5-leftovers.md).

import (
	"encoding/binary"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/vfs"
)

// reviewOverLine is a node behind that many takeovers, by its kept activation alone.
func reviewOverLine(t *testing.T, takeovers int) (*besideFiles, record.NormalAuthority) {
	t.Helper()
	b := newBeside(t)
	now := b.life(1, nil)
	x := b.justKept()
	for i := len(x.Lineage); i < takeovers; i++ {
		x.Lineage = append(x.Lineage, record.Hash{0xee, byte(i >> 8), byte(i)})
	}
	raw, err := record.EncodeSeenActivation(x)
	if err == nil {
		err = b.process().writeActivation(raw)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b, now
}

// I3 keeps a join record under each new authority, and the store of those takes 1,024 authorities. It is the first thing that I3 does behind the
// authority, so a full one is found behind C1. The last takeover that the line lets through has to find room there.
func TestReviewOverTheJoinRecordsFitTheLine(t *testing.T) {
	const takeovers = record.MaxSeenLineage - 1
	b, _ := reviewOverLine(t, takeovers)
	if err := b.process().Room(); err != nil {
		t.Fatal(err)
	}
	root, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	joins, err := participant.OpenJoinStore(t.Context(), root, id(1))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = joins.Close() }()
	self := record.Launch{Node: id(2), Incarnation: id(20)}
	guest := codec.Target{VM: id(30)}
	guest.Launch.Node, guest.Launch.Incarnation, guest.Launch.Launch = id(2), id(31), id(32)
	for i := range takeovers + 2 { // the first authority, one for each takeover, and the next one
		var by record.Hash
		binary.BigEndian.PutUint64(by[:], uint64(i+1))
		if err := joins.Keep(t.Context(), participant.Join{Authority: by, Daemon: self, Guest: guest, Generation: id(20)}, nil); err != nil {
			t.Fatalf("takeover %d of %d, which D1 let through: %v", i, takeovers+1, err)
		}
	}
}

// Each takeover adds the fence of every launch of the lost node that it excluded, and an authority takes 4,096. L1 finds that, behind C1.
func TestReviewOverTheFencesFit(t *testing.T) {
	b := newBeside(t)
	full := b.old
	full.Volumes = slices.Clone(full.Volumes[:1])
	full.FenceLineage = nil
	for i := range 4096 {
		var h record.Hash
		binary.BigEndian.PutUint64(h[:], uint64(i+1))
		full.FenceLineage = append(full.FenceLineage, h)
	}
	raw, err := record.EncodeNormalAuthority(full)
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, b.name, string(raw), 0o600)
	room := b.process().Room()
	next := func(old record.NormalAuthority) error {
		p := record.TransitionPromise{PredecessorAuthority: ptHash(t, old), RegistryRevision: old.RegistryRevision, Epoch: old.Volumes[0].Epoch + 1}
		third := old.Admitted[slices.IndexFunc(old.Admitted, func(n record.UUID) bool { return n != old.Sequencer.Node && n != old.OwnerPartner.Node })]
		_, err := resolved.Successor(old, p, id(77), [2]record.Launch{old.OwnerPartner, {Node: third, Incarnation: id(40)}}, []record.Hash{{0xff}})
		return err
	}
	less := full
	less.FenceLineage = full.FenceLineage[:4095]
	if err := next(less); err != nil {
		t.Fatal("with room for one fence more:", err)
	}
	if err := next(full); err != nil && room == nil {
		t.Errorf("D1 finds room, and behind C1 no successor can be made: %v", err)
	}
}

// A rollback ends every authority that the directories have, and they all stay. So whatever a disk takes, a rollback has to take too: also behind the
// last takeover, and with what ended attempts left (rollback: TestARollbackBehindAllTakeovers).
func TestReviewOverARollbackStaysPossible(t *testing.T) {
	b := newBeside(t)
	now := b.life(20, nil)
	for i := 0; i < maxSuccessorsEver-30 || b.process().room() == nil; i++ { // the look reads every file
		if i > maxSuccessorsEver {
			t.Fatal("the disk takes one more behind every bound")
		}
		ended := now // of an attempt that came as far as I3
		ended.Volumes = slices.Clone(ended.Volumes)
		ended.Volumes[0].Epoch--
		ended.FenceLineage = []record.Hash{{0xee, byte(i), byte(i >> 8)}}
		raw, err := record.EncodeNormalAuthority(ended)
		if err != nil {
			t.Fatal(err)
		}
		writeRaw(t, b.process().path(ptHash(t, ended)), string(raw), 0o600)
	}
	stored := 1 // the first one
	if err := b.process().each(successorInfix, 2*len(record.Hash{}), func(os.DirEntry) error { stored++; return nil }); err != nil {
		t.Fatal(err)
	}
	if stored <= record.MaxSeenLineage || 3*(stored-1)+1 > coord.MaxRolledBack {
		t.Errorf("each of three disks has room for %d authorities, and a rollback ends at most %d", stored, coord.MaxRolledBack)
	}
}

// To remove old files is no write that anybody relies on, so a failed sync of it must not hold the next takeover, as part 21 says.
func TestReviewOverAFailedSyncHoldsNothing(t *testing.T) {
	b := newBeside(t)
	now := b.life(2, nil)
	s := b.process()
	s.syncDir = func(string) error { return errors.New("the disk was busy") }
	if _, err := s.dropBases(ptHash(t, now)); err == nil {
		t.Fatal("no error")
	}
	s.syncDir = syncDirectory
	if err := s.Room(); err != nil {
		t.Errorf("the plan and D1: %v", err)
	}
	if _, _, err := s.KeptActivation(); err != nil {
		t.Errorf("what the node keeps: %v", err)
	}
	if _, err := s.dropBases(ptHash(t, now)); err != nil {
		t.Errorf("the next try: %v", err)
	}
}

// How long Room, which each plan, D1 and D5 ask first, takes at the bound.
func TestReviewOverHowLongRoomTakes(t *testing.T) {
	b, now := reviewOverLine(t, record.MaxSeenLineage-1)
	for i := range 1000 {
		var h record.Hash
		binary.BigEndian.PutUint64(h[:], uint64(i+1000))
		now.FenceLineage = append(now.FenceLineage, h)
	}
	slices.SortFunc(now.FenceLineage, func(x, y record.Hash) int { return slices.Compare(x[:], y[:]) })
	s := b.process()
	for i := range maxSuccessorsEver - 3 {
		a := now
		a.Volumes = slices.Clone(now.Volumes)
		for j := range a.Volumes {
			a.Volumes[j].Epoch = 1
		}
		a.ManifestVersion = uint64(1000 + i)
		raw, err := record.EncodeNormalAuthority(a)
		if err != nil {
			t.Fatal(err)
		}
		writeRaw(t, s.path(ptHash(t, a)), string(raw), 0o600)
	}
	began := time.Now()
	err := s.Room()
	t.Logf("all authorities of 1000 fences: %v, %v", time.Since(began), err)
}
