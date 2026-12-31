package normalnode

// What I3 puts on the disk of a node of the pair before the commit (successor_prepare.go), and what a later look makes of it. The whole
// way is in internal/daemoncli/takeovercold_commit_linux_test.go.

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
	"golang.org/x/sys/unix"
)

// A node that never served passes over the copy that it never got. One word that it may have served, or anything that is not known of its
// own journals, and the missing copy counts.
func TestAMissingCopyAtANodeThatNeverServed(t *testing.T) {
	for name, x := range map[string]struct {
		edit func(*planDisk)
		left int // of the two streams
	}{
		"it never served":       {func(*planDisk) {}, 1},
		"an earlier launch too": {func(d *planDisk) { d.streams = append(d.streams, d.streams[0]) }, 2},
		"the first authority":   {func(d *planDisk) { d.authority.ManifestVersion = 1 }, 2},
		"a frame of a client":   {func(d *planDisk) { d.streams[0].facts.acted = 2 }, 2},
		"an earlier empty one too": {func(d *planDisk) {
			d.streams = append(d.streams, planStream{stream: d.streams[0].stream, src: &segment.OriginSource{}, first: 1})
		}, 2},
		"no frame":                          {func(d *planDisk) { d.streams[0].through, d.streams[0].facts.launches = 0, nil }, 2},
		"no frame of the launch that has C": {func(d *planDisk) { d.streams[0].facts.launches = []record.UUID{planID(99)} }, 2},
		"a node that has no role there": {func(d *planDisk) {
			d.authority.OwnerPartner.Node, d.streams[0].facts.launches = planID(3), []record.UUID{planID(99)}
		}, 1},
		"frames that a trim took":    {func(d *planDisk) { d.streams[0].first = 2 }, 2},
		"a journal with a doubt":     {func(d *planDisk) { d.streams[0].err = errors.New("damaged") }, 2},
		"a journal without a way":    {func(d *planDisk) { d.streams[0].src = nil }, 2},
		"no journal":                 {func(d *planDisk) { d.streams[0].stream.Origin = planID(3) }, 2},
		"journals that nobody knows": {func(d *planDisk) { d.unknown = errors.New("a directory cannot be read") }, 2},
	} {
		a := planGood(t).authority
		a.ManifestVersion, a.OwnerPartner = 2, record.Launch{Node: planID(2), Incarnation: planID(21)}
		d := planDisk{self: planID(2), authority: a, streams: []planStream{
			{stream: record.OriginStream{Origin: planID(2)}, src: &segment.OriginSource{}, first: 1, through: 1, facts: frameFacts{launches: []record.UUID{planID(21)}}},
			{stream: record.OriginStream{Origin: planID(1)}, absent: true, err: errors.New("no copy")}}}
		x.edit(&d)
		d.passesAbsent()
		if len(d.streams) != x.left {
			t.Errorf("%s: %d streams are left", name, len(d.streams))
		}
	}
}

// Every kind but these counts as service, also one that comes later.
func TestIdleKinds(t *testing.T) {
	var got []uint16
	for kind := range uint16(1 << 12) {
		if idleKind(kind) {
			got = append(got, kind)
		}
	}
	want := []uint16{record.NormalOpen, record.NormalFrontierKind, record.NormalCloseKind, record.NormalForwardedReportKind, record.NormalRecoveryKind, record.NormalTransitionManifestKind,
		record.NormalLossRecoveryKind} // the last one is the second frame of A under the authority of a rollback, from before its first write
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%v, not %v", got, want)
	}
}

// The first frame is written once, by whichever launch of the code, and it is an ordinary one of the journal.
func TestTheFirstFrameUnderASuccessor(t *testing.T) {
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	a := planGood(t).authority
	self := a.OwnerPartner
	stream := planStreamOf(a, 2, 41)
	limits := segment.OriginLimits{Instance: segment.Limits{Segments: 8, Bytes: 1 << 20}}
	for range 2 {
		s := NewSharedJournals(disk, limits)
		for range 2 {
			if err := s.begin(t.Context(), stream, self); err != nil {
				t.Fatal(err)
			}
		}
		j, err := s.Journal(t.Context(), stream)
		if err != nil || j.Next() != 2 {
			t.Fatalf("%v, the next frame is %d", err, j.Next())
		}
		if _, err := j.EachBack(t.Context(), func(raw []byte, ref record.NormalRef) (bool, error) {
			if f, err := record.DecodeNormal(raw); err != nil || ref.Kind != record.NormalOpen || f.Creator != self {
				t.Errorf("%+v, %v", f, err)
			}
			return true, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// V1 finds the base of I3 and needs no room for a second one. Other bytes under that name are replaced, and a link is refused.
func TestTheSameBaseIsNotWrittenTwice(t *testing.T) {
	x := newInheriting(t, 975)
	s, err := NewSuccessorFiles(filepath.Join(t.TempDir(), "authority"), id(1))
	if err != nil {
		t.Fatal(err)
	}
	a := newPartnerWorld(t).authority
	raw, err := record.EncodeNormalAuthority(a)
	hash := ptHash(t, a)
	if err = errors.Join(err, os.WriteFile(s.path(hash), raw, 0o600)); err != nil {
		t.Fatal(err)
	}
	n := &Node{takeover: &takeoverStart{successors: s}}
	if ok, err := s.hasBase(hash); ok || err != nil {
		t.Fatalf("before: %t %v", ok, err)
	}
	if _, err := n.saveBase(t.Context(), hash, x.k); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.hasBase(hash); !ok || err != nil {
		t.Fatalf("behind it: %t %v", ok, err)
	}
	rename := s.rename
	s.rename = func(string, string) error { return unix.ENOSPC }
	if files, err := n.saveBase(t.Context(), hash, x.k); err != nil || len(files) != 2 {
		t.Fatalf("again, without room: %v %v", files, err)
	}
	s.rename = rename
	whole, err := os.ReadFile(s.BasePath(hash))
	if err != nil {
		t.Fatal(err)
	}
	for what, other := range map[string][]byte{"shorter": whole[:len(whole)-1], "another last byte": append(slices.Clone(whole[:len(whole)-1]), whole[len(whole)-1]^1)} {
		if err := os.WriteFile(s.BasePath(hash), other, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := n.saveBase(t.Context(), hash, x.k)
		if now, bad := os.ReadFile(s.BasePath(hash)); err != nil || bad != nil || !slices.Equal(now, whole) {
			t.Errorf("%s: %v %v, %d bytes", what, err, bad, len(now))
		}
	}
	if err := errors.Join(os.Rename(s.BasePath(hash), s.name+".aside"), os.Symlink(s.name+".aside", s.BasePath(hash))); err != nil {
		t.Fatal(err)
	}
	if _, err := n.saveBase(t.Context(), hash, x.k); !errors.Is(err, ErrBaseFile) {
		t.Errorf("a link: %v", err)
	}
	if ok, err := s.hasBase(hash); ok || err != nil {
		t.Errorf("a link counts as a base: %t %v", ok, err)
	}
}
