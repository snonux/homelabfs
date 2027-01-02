package normalnode

// A node that is started again behind its answer to D3 opens no journal in that launch (task ad5, slice 9c-2).

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// unopened is node 2, which answered D3 in its launch before, and the disk that this launch left.
type unopened struct {
	*heldNode
	n    *Node
	c    *CatchUp
	dir  string
	disk *reviewT3Disk
	a, b record.OriginStream // the streams of the nodes 3, which is A, and 4
	own  record.OriginStream
	next uint64 // the frame behind the last one of own
}

// It has four frames of A, of which the last names slot 7, two of B, and both confirmed in its own stream.
func newUnopened(t *testing.T) *unopened {
	t.Helper()
	h := gateAnswered(t)
	u := &unopened{heldNode: h, dir: t.TempDir(), a: originStream(h.auth, id(3), id(63)), b: originStream(h.auth, id(4), id(64)), own: originStream(h.auth, id(2), id(61))}
	if err := os.Chmod(u.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := vfs.NewOS(t.Context(), u.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	u.disk = &reviewT3Disk{Backend: root}
	u.serves(4, 2)
	u.disk.writes = nil
	u.n = h.start()
	h.held(u.n, HeldGates, FloorComplete)
	u.c = &CatchUp{self: u.n.repl.local, repl: u.n.repl, journals: NewSharedJournals(u.disk, trimLimits)}
	u.n.journal = u.disk
	u.n.catchUp.Store(u.c)
	return u
}

// serves is what the launch before took of A and B, and confirmed.
func (u *unopened) serves(ofA, ofB uint64) {
	u.t.Helper()
	before := record.Launch{Node: id(2), Incarnation: id(21)}
	own, err := NewSharedJournals(u.disk, trimLimits).Journal(u.t.Context(), u.own)
	if err != nil {
		u.t.Fatal(err)
	}
	rcv, err := receiver.Open(u.t.Context(), receiver.Config{Backend: u.disk, Self: before, Authority: u.auth, Volume: id(13), Own: own.OriginSource, OwnStream: u.own, OwnLimits: trimLimits, CopyLimits: trimLimits, Interval: time.Nanosecond})
	if err != nil {
		u.t.Fatal(err)
	}
	take := func(s record.OriginStream, raw []byte) {
		u.t.Helper()
		if r, err := rcv.Ingest(u.t.Context(), s.Origin, raw); err != nil || r.Action != receiver.Appended {
			u.t.Fatal(r, err)
		}
	}
	for n := uint64(1); n < ofA; n++ {
		take(u.a, ownFrameOf(u.t, u.a, n, u.auth.Sequencer))
	}
	take(u.a, u.slotFrame(ofA))
	for n := uint64(1); n <= ofB; n++ {
		take(u.b, ownFrame(u.t, u.b, n))
	}
	if err := rcv.Flush(u.t.Context()); err != nil {
		u.t.Fatal(err)
	}
	u.next = own.Next()
}

// slotFrame is frame n of A and names slot 7.
func (u *unopened) slotFrame(n uint64) []byte {
	u.t.Helper()
	grant := record.NormalRef{Stream: u.a, Sequence: 1, Creator: u.auth.Sequencer, Kind: record.NormalGrantKind, SHA256: record.Hash{1}}
	origin := u.b
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: u.a, Sequence: n, Operation: id(42), Creator: u.auth.Sequencer, Payload: record.MemoryAcceptance{Grant: grant,
		Slot: record.OrderedSlot{Authority: u.hash(), Sequencer: u.auth.Sequencer, Serial: 7}, Origin: origin, Recipient: u.auth.Sequencer, Phase: 1, Target: grant, Dependencies: []record.NormalRef{grant}}})
	if err != nil {
		u.t.Fatal(err)
	}
	return raw
}

// at is the file of frame n of s, or its directory with n = 0, as the copy that it is unless it is an own one.
func (u *unopened) at(s record.OriginStream, n uint64) string {
	name := segment.OriginDirectory(s)
	if s.Origin != id(2) {
		name = "replica" + strings.TrimPrefix(name, "origin")
	}
	if n > 0 {
		name += "/" + segment.FrameName(n)
	}
	return filepath.Join(u.dir, name)
}

func (u *unopened) must(err error) {
	u.t.Helper()
	if err != nil {
		u.t.Fatal(err)
	}
}

func (u *unopened) write(name string, raw []byte) {
	u.t.Helper()
	u.must(errors.Join(os.MkdirAll(filepath.Dir(name), 0o700), os.WriteFile(name, raw, 0o600)))
}

func (u *unopened) flip(name string) {
	u.t.Helper()
	raw, err := os.ReadFile(name)
	u.must(err)
	raw[len(raw)/2] ^= 1
	u.write(name, raw)
}

// discovery is what the facts say of WAITING(discovery), "" if they do not have it.
func (u *unopened) discovery() string {
	u.t.Helper()
	f := u.facts(u.n)
	reason := ""
	for _, b := range f.Blocks {
		if b.Name == BlockDiscovery {
			reason += b.Reason
		}
	}
	if known := slices.Equal(f.Members, []record.UUID{id(13)}); known != (reason == "") {
		u.t.Fatalf("members %v beside %q", f.Members, reason)
	}
	return reason
}

// The whole disk of such a node is known, and all that its journals say: a wait for discovery would never end, as
// nobody opens them. No checkpoint and no selected slot is here, and that is said as at every other node.
func TestFactsOfANodeThatOpenedNoJournal(t *testing.T) {
	u := newUnopened(t)
	before := diskFiles(t, u.disk)
	for range 2 {
		f := u.facts(u.n)
		if !slices.Equal(factNames(f), []string{takeover.BlockCannotServe, BlockRetirement, BlockNoSlot, BlockNamelessEnd}) || !slices.Equal(f.Members, []record.UUID{id(13)}) || !slices.Equal(f.Answered, []record.UUID{id(92)}) || !f.Room {
			t.Fatalf("%q members %v answered %v room %v", factNames(f), f.Members, f.Answered, f.Room)
		}
	}
	d := u.n.planDisk(t.Context(), u.auth, u.hash())
	if s := d.shown(); !s.All || s.AtLeast != 7 || len(s.Streams) != 3 || s.Streams[1].Through+s.Streams[2].Through != 6 {
		t.Fatalf("%+v, %v", s, d.doubt())
	}
	u.changedNothing(before)
}

// changedNothing: not one byte, no sync, and no journal is open behind the look.
func (u *unopened) changedNothing(before map[string]string) {
	u.t.Helper()
	after := diskFiles(u.t, u.disk)
	for name, data := range before {
		if got, ok := after[name]; !ok || got != data {
			u.t.Errorf("%s changed", name)
		}
	}
	if len(after) != len(before) || len(u.disk.writes) != 0 || len(u.c.journals.open) != 0 {
		u.t.Errorf("%d files, before %d; writes %q; %d journals are open", len(after), len(before), u.disk.writes, len(u.c.journals.open))
	}
}

// What cannot be read, or is not all that this node confirmed, is a wait that names it. The end of a write that was
// cut off is none in a copy that never confirmed it, as an open sets it aside; nothing is set aside here.
func TestFactsOverADamagedDiskThatNobodyOpened(t *testing.T) {
	half := func(raw []byte) []byte { return raw[:len(raw)/2] }
	for name, c := range map[string]struct {
		ruin func(*unopened)
		says string // "" for no wait
	}{
		"a torn tail of its own":        {func(u *unopened) { u.write(u.at(u.own, u.next), half(ownFrame(u.t, u.own, u.next))) }, "journal-repair-tail"},
		"an empty last file of its own": {func(u *unopened) { u.write(u.at(u.own, u.next), nil) }, "journal-repair-tail"},
		"a torn tail of a copy":         {func(u *unopened) { u.write(u.at(u.b, 3), half(ownFrame(u.t, u.b, 3))) }, ""},
		"a confirmed frame is torn":     {func(u *unopened) { u.write(u.at(u.b, 2), half(ownFrame(u.t, u.b, 2))) }, "confirmed frame 2 of it"},
		"a confirmed frame is gone":     {func(u *unopened) { u.must(os.Remove(u.at(u.b, 2))) }, "confirmed frame 2 of it"},
		"another frame in its place": {func(u *unopened) {
			u.write(u.at(u.b, 2), ownFrameOf(u.t, u.b, 2, record.Launch{Node: id(4), Incarnation: id(97)}))
		}, "confirmed frame 2 of it"},
		"a damaged frame of its own":    {func(u *unopened) { u.flip(u.at(u.own, 1)) }, "(origin 00000000-0000-0000-0000-000000000002"},
		"a damaged last one of its own": {func(u *unopened) { u.flip(u.at(u.own, u.next-1)) }, "(origin 00000000-0000-0000-0000-000000000002"},
		"a damaged frame of a copy":     {func(u *unopened) { u.flip(u.at(u.a, 2)) }, "(origin 00000000-0000-0000-0000-000000000003"},
		"a gap in a copy":               {func(u *unopened) { u.must(os.Remove(u.at(u.a, 2))) }, "gap"},
		"a whole copy is gone":          {func(u *unopened) { u.must(os.RemoveAll(filepath.Dir(u.at(u.b, 0)))) }, "(origin 00000000-0000-0000-0000-000000000004"},
		"one of two copies is gone":     {func(u *unopened) { u.must(os.Rename(u.at(u.b, 0), u.at(originStream(u.auth, id(4), id(65)), 0))) }, "identity"},
		"its own journal is gone":       {func(u *unopened) { u.must(os.RemoveAll(u.at(u.own, 0))) }, "no journal of its own"},
		"a foreign file":                {func(u *unopened) { u.write(filepath.Join(u.at(u.a, 0), "note"), nil) }, "metadata"},
		"a foreign directory":           {func(u *unopened) { u.must(os.Mkdir(filepath.Join(filepath.Dir(u.at(u.a, 0)), "x"), 0o700)) }, "is no copy"},
		"the frames of another install": {func(u *unopened) { u.write(u.at(u.b, 1), ownFrame(u.t, ofAnother(u.b), 1)) }, "identity"},
		"a journal of another install": {func(u *unopened) {
			u.write(u.at(originStream(u.auth, id(2), id(66)), 1), ownFrame(u.t, ofAnother(u.own), 1))
		}, "identity"},
		"a conflict that was kept": {func(u *unopened) {
			u.write(strings.Replace(u.at(u.a, 0), "replica-v3", "replica-quarantine-v3", 1)+"/x.bin", []byte("x"))
		}, "in conflict"},
		"a copy that a resync began": {func(u *unopened) {
			policy := record.NormalRef{Stream: u.a, Sequence: 3, Creator: u.auth.Sequencer, Kind: record.NormalReplicaPolicyKind, SHA256: record.Hash{1}}
			raw, err := segment.EncodeOriginAnchor(segment.OriginAnchor{First: 6, LastHash: record.Hash{2}, Basis: segment.AnchorResync, Ref: policy, Checkpoint: record.Hash{3}})
			u.must(err)
			u.write(filepath.Join(u.at(originStream(u.auth, id(4), id(65)), 0), segment.OriginAnchorName(0)), raw)
		}, "a resync put its beginning there"},
		"an empty journal of its own":    {func(u *unopened) { u.must(os.Mkdir(u.at(originStream(u.auth, id(2), id(66)), 0), 0o700)) }, ""},
		"an epoch before, with journals": {func(u *unopened) { u.write(u.at(ofAnother(u.own), 1), ownFrame(u.t, ofAnother(u.own), 1)) }, ""}, // that is for the check of earlier data
	} {
		t.Run(name, func(t *testing.T) {
			u := newUnopened(t)
			c.ruin(u)
			before := diskFiles(t, u.disk)
			if got := u.discovery(); (got == "") != (c.says == "") || !strings.Contains(got, c.says) {
				t.Fatalf("%q, want %q", got, c.says)
			}
			u.changedNothing(before)
		})
	}
}

// ofAnother is the stream s of an install with another configuration.
func ofAnother(s record.OriginStream) record.OriginStream {
	s.Configuration = id(99)
	return s
}

// The journals of another install alone hold the node by the check before each install, and its name is a block,
// beside the wait for what is not here.
func TestFactsOverTheDiskOfAnotherInstall(t *testing.T) {
	u := newUnopened(t)
	u.must(errors.Join(os.RemoveAll(filepath.Join(u.dir, "origin-v3")), os.RemoveAll(filepath.Join(u.dir, "replica-v3"))))
	u.write(u.at(ofAnother(u.own), 1), ownFrame(t, ofAnother(u.own), 1))
	if ok, err := u.n.InstallAuthority(); ok || !errors.Is(err, ErrEarlierData) {
		t.Fatal(ok, err)
	}
	if names := factNames(u.facts(u.n)); !slices.Contains(names, BlockNotInstalled) || !slices.Contains(names, BlockDiscovery) {
		t.Fatal(names)
	}
}

// A closure checkpoint that covers more of a stream than is here, and one that cannot be read: both are waits.
func TestALookComparesWithTheClosureCheckpoint(t *testing.T) {
	u := newUnopened(t)
	last, err := record.NormalReference(ownFrame(t, u.b, 2))
	u.must(err)
	next, err := record.NormalReference(ownFrame(t, u.b, 3))
	u.must(err)
	gone := next
	gone.Stream.Journal = id(65)
	for _, c := range []struct {
		covers *record.NormalRef
		err    error
		all    bool
	}{{&last, nil, true}, {&next, nil, false}, {&gone, nil, false}, {nil, errors.New("bad"), false}} {
		d := planDisk{checkpointErr: c.err}
		if c.covers != nil {
			d.checkpoint = &planCheckpoint{sources: []record.SourceCut{{Stream: c.covers.Stream, Through: c.covers.Sequence, Last: c.covers}}}
		}
		before, still := u.c.still()
		if u.c.lookUnopened(t.Context(), u.auth, u.hash(), before, &d); !still || d.all() != c.all {
			t.Errorf("%+v: %v", c, d.doubt())
		}
	}
}

// The time of a look ends in the middle of the journals: that is said as a lack of time and never as damage.
func TestALookThatHasTooLittleTime(t *testing.T) {
	for n := range int32(12) { // 8 frames are opened to verify them, and some again
		u := newUnopened(t)
		ctx, cancel := context.WithCancel(t.Context())
		var opened atomic.Int32
		u.disk.look = func(string) error {
			if opened.Add(1) > n {
				cancel()
			}
			return ctx.Err()
		}
		before, _ := u.c.still()
		var d planDisk
		if u.c.lookUnopened(ctx, u.auth, u.hash(), before, &d); d.all() || !d.onlyLate() {
			t.Fatalf("after %d opens: %v", n, d.doubt())
		}
		cancel()
	}
}

// At a disk that hangs the facts come in their time. The look that hangs holds up neither an open of a journal nor an
// install; what it reads beside one is thrown away, and so it is beside a round that begins.
func TestALookThatHangsHoldsUpNobody(t *testing.T) {
	u := newUnopened(t)
	hangs := func() (free, there chan struct{}) {
		free, there = make(chan struct{}), make(chan struct{}, 100)
		u.disk.look = func(name string) error {
			if strings.HasPrefix(name, "replica-v3") {
				there <- struct{}{}
				<-free
			}
			return nil
		}
		return free, there
	}
	free, _ := hangs()
	u.n.takeover.looks.grace = 20 * time.Millisecond
	ctx, end := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer end()
	if f, err := u.n.ownFacts(ctx, record.Launch{}); err != nil || ctx.Err() != nil || !slices.Equal(factNames(f), []string{takeover.BlockCannotServe, BlockDiskHangs, BlockRetirement}) {
		t.Fatalf("%+v %v", f, err)
	}
	close(free)
	u.must(u.n.takeover.looks.end(time.Now().Add(time.Minute)))

	for name, meanwhile := range map[string]func(){
		"an install": func() { _ = u.n.repl.Install(u.auth) }, // the answer refuses it later, when it has the lock
		"a round":    func() { u.c.begins()() },
	} {
		if name == "an install" {
			u.n.repl.before = nil // as if nothing held it
		}
		free, there := hangs()
		looked := make(chan planDisk, 1)
		go func() { looked <- u.n.planDisk(t.Context(), u.auth, u.hash()) }()
		<-there
		own := originStream(u.auth, id(2), id(byte(100+len(name))))
		if _, err := u.c.journals.Journal(t.Context(), own); err != nil {
			t.Fatal(err)
		}
		meanwhile()
		close(free)
		if d := <-looked; d.all() || !errors.Is(d.unknown, errLookedBeside) || len(d.streams) != 0 || d.slot != 0 {
			t.Fatalf("%s: %+v", name, d)
		}
		u.n.repl.auth.Uninstall()
	}
}

// While somebody may write no look begins, and it says that this passes.
func TestNoLookBesideAWriter(t *testing.T) {
	u := newUnopened(t)
	over := u.c.begins()
	if d := u.n.planDisk(t.Context(), u.auth, u.hash()); d.unknown == nil || !strings.Contains(d.unknown.Error(), "begins at this moment") {
		t.Fatal(d.unknown)
	}
	over()
	if d := u.n.planDisk(t.Context(), u.auth, u.hash()); !d.all() {
		t.Fatal(d.doubt())
	}
	u.n.repl.before = nil
	if err := u.n.repl.Install(u.auth); err != nil {
		t.Fatal(err)
	}
	if _, still := u.c.still(); still {
		t.Fatal("a look begins beside an authority with rights")
	}
}

// D4 of the next attempt opens the journals of the launches before. The look reads them as they are open.
func TestALookBehindD4(t *testing.T) {
	u := newUnopened(t)
	if _, err := u.c.journals.Earlier(t.Context(), u.auth, id(2), id(60)); err != nil {
		t.Fatal(err)
	}
	if d := u.n.planDisk(t.Context(), u.auth, u.hash()); !d.all() || len(u.c.journals.open) != 1 {
		t.Fatal(d.doubt())
	}
}
