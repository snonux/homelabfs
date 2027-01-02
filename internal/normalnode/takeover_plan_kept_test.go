package normalnode

// A look for a takeover plan goes on where the last one stopped (task ad5), and comes to the same as one that
// reads all.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// keptWorld has four journals that somebody writes, trims, cuts and replaces, and the looks at them.
type keptWorld struct {
	t       *testing.T
	r       *rand.Rand
	disk    *reviewT3Disk
	auth    record.NormalAuthority
	hash    record.Hash
	install uint64
	streams []record.OriginStream
	frames  map[record.OriginStream][][]byte // from the first one on, also those that a trim took
	first   map[record.OriginStream]uint64
	srcs    map[record.OriginStream]*SharedJournal
	journal *SharedJournals
	kept    planKept
	now     time.Time
	opened  int
}

const keptInstance = 4 // frames

func newKeptWorld(t *testing.T, seed uint64) *keptWorld {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	f := planGood(t)
	w := &keptWorld{t: t, r: rand.New(rand.NewPCG(seed, 5)), disk: &reviewT3Disk{Backend: sim}, auth: f.authority, hash: f.hash, install: 1, now: time.Unix(1000, 0),
		frames: map[record.OriginStream][][]byte{}, first: map[record.OriginStream]uint64{}}
	w.kept.now, w.kept.span = func() time.Time { return w.now }, 3
	// Two journals of A, as only those have transactions, and two of this node.
	w.streams = []record.OriginStream{planStreamOf(f.authority, 1, 40), planStreamOf(f.authority, 2, 41), planStreamOf(f.authority, 1, 42), planStreamOf(f.authority, 2, 44)}
	w.opens()
	return w
}

func planStreamOf(a record.NormalAuthority, origin, journal byte) record.OriginStream {
	v := a.Volumes[0]
	return record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: planID(origin), Journal: planID(journal)}
}

func (w *keptWorld) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// opens is a new launch, or another round: every source is a new one.
func (w *keptWorld) opens() {
	w.t.Helper()
	w.journal, w.srcs = NewSharedJournals(w.disk, segment.OriginLimits{Instance: segment.Limits{Segments: keptInstance, Bytes: 1 << 20}}), map[record.OriginStream]*SharedJournal{}
	for _, s := range w.streams {
		j, err := w.journal.Journal(w.t.Context(), s)
		w.must(err)
		if next := uint64(len(w.frames[s])) + 1; j.Next() != next {
			w.t.Fatalf("the journal ends before %d, not %d", j.Next(), next)
		}
		w.srcs[s], w.first[s] = j, max(w.first[s], 1)
	}
}

// payload is a random one: of a slot of this or of another authority, of a transaction, of a word about a copy, or of nothing.
func (w *keptWorld) payload(s record.OriginStream, n uint64, by record.Launch) any {
	of := w.streams[w.r.IntN(4)]
	slot := record.OrderedSlot{Authority: w.hash, Sequencer: w.auth.Sequencer, Serial: 1 + w.r.Uint64N(50)}
	if w.r.IntN(4) == 0 {
		slot.Authority = record.Hash{9}
	}
	ref := func(kind uint16) record.NormalRef {
		return record.NormalRef{Stream: of, Sequence: 1 + w.r.Uint64N(9), Creator: record.Launch{Node: of.Origin, Incarnation: planID(byte(w.r.IntN(3)))}, Kind: kind, SHA256: record.Hash{byte(w.r.IntN(2)) + 1}}
	}
	grant := record.NormalRef{Stream: w.streams[0], Sequence: 1, Creator: w.auth.Sequencer, Kind: record.NormalGrantKind, SHA256: record.Hash{1}}
	certificate := grant
	certificate.Sequence, certificate.Kind = 2, record.NormalSelectionKind
	own, err := record.NormalAuthorityHash(w.auth)
	w.must(err)
	header := record.TxnSlot{Authority: w.auth, Slot: record.OrderedSlot{Authority: own, Sequencer: w.auth.Sequencer, Serial: 1}, Baseline: record.Hash{5}, Origin: planStreamOf(w.auth, 3, 43), OriginLaunch: planLaunchOf(3, 80), Recipient: w.auth.Sequencer, NoEffectResult: record.GrantResult{Code: 1}}
	switch w.r.IntN(12) {
	case 0, 1:
		return record.MemoryAcceptance{Grant: grant, Slot: slot, Origin: planStreamOf(w.auth, 3, 43), Recipient: by, Phase: 1, Target: grant, Dependencies: []record.NormalRef{grant}}
	case 2:
		if by != w.auth.Sequencer {
			break
		}
		before := slot
		slot.Serial++
		return record.SlotSelection{Grant: grant, Slot: slot, Predecessor: &record.SelectedRef{Slot: before, Certificate: certificate}, Outcome: 2, Choice: ref(record.NormalChoiceKind), Acceptance: ref(record.NormalAcceptanceKind), Volumes: []record.UUID{s.Volume}}
	case 3, 6, 7:
		if s.Origin != planID(2) || of.Origin == s.Origin {
			break
		}
		last := ref(record.NormalSeal)
		last.Sequence = 1 + last.Sequence%2 // so that several confirm the same one
		return record.NormalFrontier{Stream: of, Received: last.Sequence, Durable: last.Sequence, Sources: []record.SourceCoverage{{Stream: of, Holder: by, Through: last.Sequence, Last: last}}}
	case 4:
		if by != w.auth.Sequencer {
			break
		}
		other := planID(byte(100 + w.r.IntN(3))) // the volumes that this ties together
		two := w.auth.Volumes[0]
		two.Volume = other
		header.Authority.Volumes = []record.NormalVolume{w.auth.Volumes[0], two}
		hash, err := record.NormalAuthorityHash(header.Authority)
		w.must(err)
		header.Slot.Authority = hash
		cut := record.SelectedRef{Slot: header.Slot, Certificate: certificate}
		return record.TxnAffinity{Header: header, Closure: w.auth.Closure, ManifestVersion: 1, Members: []record.UUID{s.Volume, other}, Cuts: []record.NormalCut{{Volume: s.Volume, Selected: cut}, {Volume: other, Selected: cut}}}
	case 5:
		if w.r.IntN(3) == 0 && by == w.auth.Sequencer {
			return record.TxnSession{Header: header, Principal: record.Principal{Realm: planID(120), Subject: "u"}, Anchor: s.Volume, Nonce: planID(121), State: record.TxnSessionOpen}
		}
	}
	if n == 1 {
		return record.OriginOpen{Segment: planID(70), MaximumBytes: 1024}
	}
	return record.OriginSeal{Segment: planID(70), First: n - 1, Last: n - 1, Bytes: 1, SHA256: record.Hash{1}}
}

func (w *keptWorld) appends() {
	w.t.Helper()
	w.appendsTo(w.streams[w.r.IntN(4)])
}

func (w *keptWorld) appendsTo(s record.OriginStream) {
	w.t.Helper()
	for range 1 + w.r.IntN(6) {
		n := uint64(len(w.frames[s])) + 1
		by := record.Launch{Node: s.Origin, Incarnation: planID(byte(80 + w.r.IntN(3)))}
		if s.Origin != planID(2) {
			by = w.auth.Sequencer
		}
		payload := w.payload(s, n, by)
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: n, Operation: planID(42), Creator: by, Payload: payload})
		if err != nil {
			w.t.Fatalf("%T: %v", payload, err)
		}
		_, err = w.srcs[s].Append(w.t.Context(), raw)
		w.must(err)
		w.frames[s] = append(w.frames[s], raw)
	}
}

func (w *keptWorld) unlink(s record.OriginStream, name string) {
	w.t.Helper()
	w.must(w.disk.Unlink(w.t.Context(), segment.OriginDirectory(s)+"/"+name))
}

// trims releases one instance or more, as retention.Trim leaves it.
func (w *keptWorld) trims() {
	w.t.Helper()
	w.releases(w.streams[w.r.IntN(4)])()
}

// releases is a trim of s up to the last file that it takes. The journal hears of it by the end that it gives.
func (w *keptWorld) releases(s record.OriginStream) (reopens func()) {
	w.t.Helper()
	sealed := slices.DeleteFunc(w.srcs[s].Instances(), func(i segment.OriginInstance) bool { return !i.Sealed })
	if len(sealed) == 0 {
		return func() {}
	}
	last := sealed[w.r.IntN(len(sealed))]
	other := w.streams[(slices.Index(w.streams, s)+1)%4]
	anchor, err := segment.EncodeOriginAnchor(segment.OriginAnchor{Index: uint64(last.Index) + 1, First: last.Last + 1, PreviousSeal: w.sealHash(s, last.Index), LastHash: sha256.Sum256(w.frames[s][last.Last-1]), Basis: segment.AnchorRelease,
		Ref: record.NormalRef{Stream: other, Sequence: 1, Creator: record.Launch{Node: other.Origin, Incarnation: planID(80)}, Kind: record.NormalSourceReleaseKind, SHA256: record.Hash{1}}, Checkpoint: record.Hash{2}})
	w.must(err)
	f, err := w.disk.Open(w.t.Context(), segment.OriginDirectory(s)+"/"+segment.OriginAnchorName(uint64(last.Index)+1), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	w.must(err)
	_, err = f.WriteAt(w.t.Context(), anchor, 0)
	w.must(errors.Join(err, f.Sync(w.t.Context()), f.Close()))
	w.srcs[s].Releases(last.Last + 1)
	for _, i := range sealed {
		if i.Index > last.Index {
			break
		}
		for n := i.First; n <= i.Last; n++ {
			w.unlink(s, segment.FrameName(n))
		}
		w.unlink(s, fmt.Sprintf("x%020d.seal", i.Index))
	}
	w.first[s] = last.Last + 1
	return func() {
		w.t.Helper()
		w.must(w.srcs[s].Reopen(w.t.Context()))
	}
}

func (w *keptWorld) sealHash(s record.OriginStream, index int) record.Hash {
	w.t.Helper()
	i, err := w.srcs[s].SealedInstance(w.t.Context(), index)
	w.must(err)
	return sha256.Sum256(i.Seal)
}

// cuts takes the last frame of an open instance, and the journals are opened again.
func (w *keptWorld) cuts() {
	w.t.Helper()
	s := w.streams[w.r.IntN(4)]
	i := w.srcs[s].Instances()
	if len(i) == 0 || i[len(i)-1].Sealed {
		return
	}
	n := len(w.frames[s])
	w.unlink(s, segment.FrameName(uint64(n)))
	w.frames[s] = w.frames[s][:n-1]
	w.opens()
}

// replaces puts another journal under the same name, with frames of its own.
func (w *keptWorld) replaces() {
	w.t.Helper()
	s := w.streams[w.r.IntN(4)]
	dir, err := w.disk.OpenDir(w.t.Context(), segment.OriginDirectory(s))
	w.must(err)
	var names []string
	for {
		entries, err := dir.ReadDir(w.t.Context(), 64)
		for _, e := range entries {
			names = append(names, e.Name)
		}
		if err != nil {
			break
		}
	}
	w.must(dir.Close())
	for _, name := range names {
		w.unlink(s, name)
	}
	delete(w.frames, s)
	delete(w.first, s)
	w.opens()
}

func (w *keptWorld) installs() {
	w.install++
	if w.r.IntN(2) == 0 {
		w.hash[0]++
	}
}

// looks reads with what kept has, and opens so many frames at most; 0 is no limit.
func (w *keptWorld) looks(kept *planKept, opens int) planDisk {
	w.t.Helper()
	ctx, cancel := context.WithCancel(w.t.Context())
	defer cancel()
	w.opened = 0
	w.disk.look = func(string) error {
		if w.opened++; opens > 0 && w.opened > opens {
			cancel()
		}
		return ctx.Err()
	}
	defer func() { w.disk.look = nil }()
	kept.begins(w.hash, w.install)
	d := planDisk{self: planID(2), kept: kept, words: map[record.OriginStream][]record.NormalRef{}, checkpoint: &planCheckpoint{slot: 3}}
	for _, s := range w.streams {
		d.checkpoint.sources = append(d.checkpoint.sources, record.SourceCut{Stream: s, Through: 1 << 20})
		d.streams = append(d.streams, planStream{stream: s, src: w.srcs[s].OriginSource, own: s.Origin == planID(2)})
	}
	d.readAll(ctx, w.hash)
	d.kept = nil
	return d
}

// reads is the look as it was before anything was kept, over the frames that were written.
func (w *keptWorld) reads() (d planDisk) {
	w.t.Helper()
	d.words = map[record.OriginStream][]record.NormalRef{}
	for _, slotOnly := range []bool{true, false} {
		for _, s := range w.streams {
			for n := uint64(len(w.frames[s])); n >= w.first[s]; n-- {
				raw := w.frames[s][n-1]
				ref, err := record.NormalReference(raw)
				w.must(err)
				r, err := record.DecodeNormal(raw)
				w.must(err)
				if !slotOnly {
					d.work += record.WorkOf(raw)
				}
				if named := w.says(&d, s, ref, r); slotOnly && named {
					break
				}
			}
		}
	}
	return d
}

func (w *keptWorld) says(d *planDisk, s record.OriginStream, ref record.NormalRef, r record.NormalRecord) bool {
	w.t.Helper()
	if s.Origin == planID(2) {
		if d.wrote == nil {
			d.wrote = map[record.UUID]bool{}
		}
		d.wrote[ref.Creator.Incarnation] = true
		if ref.Kind == record.NormalFrontierKind {
			f, err := receiver.ValidateCheckpoint(r)
			w.must(err)
			last, had := f.Sources[0].Last, d.words[f.Stream]
			if len(had) == 0 || last.Sequence > had[0].Sequence {
				d.words[f.Stream] = []record.NormalRef{last}
			} else if last.Sequence == had[0].Sequence && !slices.Contains(had, last) {
				d.words[f.Stream] = append(had, last)
			}
		}
	}
	slot, named := phaseSlot(r.Payload) // one of a transaction counts too since r15 7b, also within a fragment
	if (named || ref.Kind >= record.TxnSessionKind && ref.Kind <= record.TxnCompleteKind) && d.transaction == "" {
		d.transaction = fmt.Sprintf("frame %d of origin %s, journal %s", ref.Sequence, s.Origin, s.Journal)
	}
	for _, dep := range transition.TransactionDependencies([]any{r.Payload}) {
		if !slices.ContainsFunc(d.dependencies, func(x transition.Dependency) bool { return x.Kind == dep.Kind && slices.Equal(x.Volumes, dep.Volumes) }) {
			d.dependencies = append(d.dependencies, dep)
		}
	}
	if !named {
		var err error
		slot, named, err = slotOf(r.Payload)
		w.must(err)
	}
	if !named || slot.Authority != w.hash {
		return false
	}
	if d.slot = max(d.slot, slot.Serial); ref.Kind == record.NormalSelectionKind {
		d.selected = max(d.selected, slot.Serial)
	}
	return true
}

// plain is d without what no plan says.
func plain(d planDisk) planDisk {
	d.streams = slices.Clone(d.streams)
	for i := range d.streams {
		d.streams[i].src = nil
	}
	return d
}

// agrees holds a look that goes on against one that begins anew, in every field, and both against the look of before.
func (w *keptWorld) agrees(did []string) {
	w.t.Helper()
	fresh, went := plain(w.looks(&planKept{}, 0)), plain(w.looks(&w.kept, 0))
	if !fresh.all() || !reflect.DeepEqual(fresh, went) {
		w.t.Fatalf("after %q:\nit goes on %+v\nanew       %+v", did, went, fresh)
	}
	ends := 0 // the last frame of each stream that has one
	for _, s := range went.streams {
		if s.through > 0 {
			ends++
		}
	}
	if again := w.looks(&w.kept, 0); w.opened != ends || !reflect.DeepEqual(plain(again), went) {
		w.t.Fatalf("after %q: %d frames are read once more, not %d", did, w.opened, ends)
	}
	old := w.reads()
	if old.slot != went.slot || old.selected != went.selected || old.transaction != went.transaction || old.work != went.work || !reflect.DeepEqual(old.wrote, went.wrote) || !reflect.DeepEqual(old.words, went.words) || !reflect.DeepEqual(old.dependencies, went.dependencies) {
		w.t.Fatalf("after %q:\nthe look says %+v\nbefore it said %+v", did, went, old)
	}
	for i, s := range w.streams {
		through := uint64(len(w.frames[s]))
		if through < w.first[s] {
			through = 0 // all of them were released
		}
		if got := went.streams[i]; got.first != w.first[s] || got.through != through || got.unread != 0 {
			w.t.Fatalf("after %q: %+v", did, got)
		}
	}
}

// Over random histories a look that goes on says what a fresh one says, whatever happened between the looks.
func TestALookThatGoesOnSaysTheSame(t *testing.T) {
	saved := 0
	for seed := range uint64(150) {
		w := newKeptWorld(t, seed)
		steps := []struct {
			name string
			do   func()
		}{{"append", w.appends}, {"append", w.appends}, {"append", w.appends}, {"trim", w.trims}, {"cut", w.cuts}, {"open", w.opens}, {"replace", w.replaces}, {"install", w.installs},
			{"time", func() { w.now = w.now.Add(time.Duration(w.r.IntN(40)) * time.Minute) }}}
		var did []string
		for range 40 {
			if s := steps[w.r.IntN(len(steps))]; w.r.IntN(3) > 0 {
				did = append(did, s.name)
				s.do()
			}
			switch w.r.IntN(4) {
			case 0:
				did = append(did, "all")
				w.agrees(did)
			case 1, 2:
				did = append(did, "a bit")
				if d := w.looks(&w.kept, 1+w.r.IntN(5)); !d.all() && !d.onlyLate() {
					t.Fatal(did, d.doubt())
				}
				saved++
			}
		}
		w.agrees(did)
	}
	t.Logf("%d looks that were too short", saved)
}

// A journal that no look can read in its time is read by a few of them, also while clients write, and each says how much is
// left. A look that begins anew never gets there.
func TestATooLongJournalIsReadInTheEnd(t *testing.T) {
	w := newKeptWorld(t, 7)
	for range 40 {
		w.appends()
	}
	left := w.looks(&planKept{}, 1).left()
	for looks := 1; ; looks++ {
		if d := w.looks(&planKept{}, 20); d.all() || !d.onlyLate() {
			t.Fatal("one look is enough, which shows nothing")
		}
		d := w.looks(&w.kept, 20)
		if d.all() {
			t.Logf("%d looks", looks)
			break
		}
		if d.left() >= left || looks > 20 {
			t.Fatalf("look %d: %d frames are left, before %d", looks, d.left(), left)
		}
		left = d.left()
		w.appends() // up to six, fewer than a look reads
	}
	w.agrees(nil)
}

// A disk that is set back under a daemon loses the ends of its journals. The next look finds it, also if the journal went on
// behind the hole and so has a last frame again.
func TestALookFindsADiskThatWasSetBack(t *testing.T) {
	for _, more := range []int{0, 1, 5} {
		w := newKeptWorld(t, 8)
		s := w.streams[0]
		for len(w.frames[s]) < 7 {
			w.appends()
		}
		w.agrees(nil)
		end := uint64(len(w.frames[s]))
		w.unlink(s, segment.FrameName(end))
		w.unlink(s, segment.FrameName(end-1))
		for range more {
			n := uint64(len(w.frames[s])) + 1
			raw, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: n, Operation: planID(42), Creator: w.auth.Sequencer, Payload: record.OriginSeal{Segment: planID(70), First: n - 1, Last: n - 1, Bytes: 1, SHA256: record.Hash{1}}})
			w.must(err)
			_, err = w.srcs[s].Append(t.Context(), raw)
			w.must(err)
			w.frames[s] = append(w.frames[s], raw)
		}
		for range 3 {
			fresh, went := plain(w.looks(&planKept{}, 0)), plain(w.looks(&w.kept, 0))
			if fresh.all() || fresh.streams[0].facts.work != went.streams[0].facts.work || went.all() || went.onlyLate() {
				t.Fatalf("%d frames later: all %t, with %d of work, and anew %d: %v", more, went.all(), went.streams[0].facts.work, fresh.streams[0].facts.work, went.doubt())
			}
		}
	}
}

// The same if another whole frame is in the place of the last one. A look whose time is over before it could see that says so, and
// forgets nothing.
func TestALookHoldsTheLastFrameAgainstTheDisk(t *testing.T) {
	w := newKeptWorld(t, 8)
	s := w.streams[0]
	for len(w.frames[s]) < 7 {
		w.appends()
	}
	w.agrees(nil)
	over, stop := context.WithCancel(t.Context())
	stop()
	w.kept.begins(w.hash, w.install)
	d := planDisk{self: planID(2), kept: &w.kept, streams: []planStream{{stream: s, src: w.srcs[s].OriginSource}}}
	if d.readAll(over, w.hash); d.all() || !d.onlyLate() || d.left() == 0 || d.streams[0].facts.work == 0 {
		t.Fatalf("%v, %d left", d.doubt(), d.left())
	}
	w.agrees(nil)
	n := uint64(len(w.frames[s]))
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: n, Operation: planID(42), Creator: w.auth.Sequencer, Payload: record.MemoryAcceptance{Grant: planGrantOf(w, s), Slot: record.OrderedSlot{Authority: w.hash, Sequencer: w.auth.Sequencer, Serial: 4000},
		Origin: planStreamOf(w.auth, 3, 43), Recipient: w.auth.Sequencer, Phase: 1, Target: planGrantOf(w, s), Dependencies: []record.NormalRef{planGrantOf(w, s)}}})
	w.must(err)
	name := segment.OriginDirectory(s) + "/" + segment.FrameName(n)
	w.must(w.disk.Unlink(t.Context(), name))
	f, err := w.disk.Open(t.Context(), name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	w.must(err)
	_, err = f.WriteAt(t.Context(), raw, 0)
	w.must(errors.Join(err, f.Close()))
	if d := w.looks(&w.kept, 0); d.slot != 4000 {
		t.Fatalf("the slot of the frame that is there now is not known: %d", d.slot)
	}
}

func planGrantOf(w *keptWorld, s record.OriginStream) record.NormalRef {
	return record.NormalRef{Stream: s, Sequence: 1, Creator: w.auth.Sequencer, Kind: record.NormalGrantKind, SHA256: record.Hash{1}}
}

// The baseline of the checkpoint is read once in an hour, not at each look and for each copy. A look whose time ends there is a wait
// that says how much is left.
func TestABaselineIsVerifiedOnce(t *testing.T) {
	w := newCoveredWorld(t, 9953)
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		t.Fatal(err)
	}
	disk := &baselineDisk{Backend: w.disk}
	w.c.journals.backend = disk
	n := &Node{repl: w.nodes[roleA].r, journal: disk}
	n.catchUp.Store(w.c)
	kept := &planKept{now: func() time.Time { return time.Unix(1000, 0) }}
	ctx, cancel := context.WithCancel(t.Context())
	disk.reads = func() error { cancel(); return ctx.Err() }
	late := n.planDiskFrom(ctx, w.authority, hash, kept)
	if late.checkpoint != nil || !errors.Is(late.checkpointErr, context.Canceled) || late.unverified == 0 || late.all() ||
		len(late.streams) < 2 || slices.ContainsFunc(late.streams, func(s planStream) bool {
		return s.stream.Origin != late.self && (s.err == nil || s.err.Error() != errPlanTime.Error())
	}) {
		t.Fatalf("%v, %d left, %v", late.checkpointErr, late.unverified, late.doubt())
	}
	f := planGood(t)
	f.disk.checkpoint, f.disk.checkpointErr, f.disk.unverified = nil, late.checkpointErr, 1023<<20
	l := planLines{}
	if f.namelessBlock(&l); len(l) != 1 || l[0].Name != BlockDiscovery || !strings.Contains(l[0].Reason, "1023 MiB") || len(l[0].Reason) > record.MaxReportText {
		t.Fatalf("%+v", l)
	}
	read := 0
	disk.reads = func() error { read++; return nil }
	for range 3 {
		if d := n.planDiskFrom(t.Context(), w.authority, hash, kept); d.checkpoint == nil || !d.all() || len(d.streams) < 2 || d.unverified != 0 {
			t.Fatal(d.checkpointErr, d.doubt())
		}
	}
	if read != 1 {
		t.Fatalf("the baseline is read %d times", read)
	}
}

// baselineDisk tells of each read of an artifact of a checkpoint.
type baselineDisk struct {
	segment.Backend
	reads func() error
}

func (d *baselineDisk) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := d.Backend.Open(ctx, name, flag, perm)
	if err != nil || !strings.HasPrefix(name, closurestore.Root+"/") || !strings.Contains(name, "/artifact-") {
		return f, err
	}
	return baselineFile{f, d}, nil
}

type baselineFile struct {
	vfs.File
	d *baselineDisk
}

func (f baselineFile) Stat(ctx context.Context) (vfs.Info, error) {
	return f.File.(vfs.Statter).Stat(ctx)
}

func (f baselineFile) ReadAt(ctx context.Context, p []byte, at int64) (int, error) {
	if err := f.d.reads(); err != nil {
		return 0, err
	}
	return f.File.ReadAt(ctx, p, at)
}

// What was read counts for an hour: a frame that rots behind the read is found after that at the latest. A frame that cannot be
// read makes the stream unknown at each look, and what is below it does not count.
func TestAKeptFrameThatRots(t *testing.T) {
	w := newKeptWorld(t, 8)
	for len(w.frames[w.streams[1]]) < 7 {
		w.appends()
	}
	w.agrees(nil)
	name := segment.OriginDirectory(w.streams[1]) + "/" + segment.FrameName(3)
	f, err := w.disk.Open(t.Context(), name, os.O_WRONLY, 0)
	w.must(err)
	_, err = f.WriteAt(t.Context(), []byte("rotten"), 40)
	w.must(errors.Join(err, f.Close()))
	w.now = w.now.Add(keptFor - time.Second)
	if d := w.looks(&w.kept, 0); !d.all() {
		t.Fatal(d.doubt())
	}
	w.now = w.now.Add(time.Second)
	fresh := plain(w.looks(&planKept{}, 0))
	for range 2 {
		d := plain(w.looks(&w.kept, 0))
		if d.all() || d.onlyLate() || d.streams[1].facts.workEnd == nil || d.streams[1].facts.work != fresh.streams[1].facts.work {
			t.Fatalf("%v", d.doubt())
		}
	}
	// Nor if what is below it was read while it was not.
	low := &w.kept.of(&planStream{stream: w.streams[1], src: w.srcs[w.streams[1]].OriginSource, own: true}).spans
	*low = append(*low, keptFacts{first: 1, last: 2, read: w.now, frameFacts: frameFacts{work: 1 << 40}})
	if d := w.looks(&w.kept, 0); d.all() || d.streams[1].facts.work != fresh.streams[1].facts.work {
		t.Fatalf("%d of work", d.streams[1].facts.work)
	}
}

// The facts of a span that names very much are not kept, and none is lost by it.
func TestKeptFactsStaySmall(t *testing.T) {
	k := keptStream{span: keptSpan}
	for n := uint64(3000); n > 0; n-- {
		one := frameFacts{work: 1}
		if n > 2100 {
			one.launches = []record.UUID{{byte(n), byte(n >> 8)}}
		}
		k.add(n, one, time.Time{})
	}
	s := planStream{first: 1, end: 3000, stands: true}
	k.tell(&s)
	if k.settle(); s.work != 3000 || s.unread != 0 || len(s.facts.launches) != 900 || len(k.spans) != 2 || k.spans[0].last != 2048 {
		t.Fatalf("%d of work, %d spans", s.work, len(k.spans))
	}
}

// Spans that come together are as old as the oldest of them, and a source that ends before what is kept has none of it.
func TestKeptSpansThatJoin(t *testing.T) {
	at := time.Unix(1000, 0)
	for _, order := range [][2]uint64{{9, 8}, {8, 9}} {
		k := keptStream{span: keptSpan}
		k.add(order[0], frameFacts{}, at)
		k.add(order[1], frameFacts{}, at.Add(keptFor/2))
		if k.settle(); len(k.spans) != 1 || k.spans[0].first != 8 || k.spans[0].last != 9 {
			t.Fatalf("%+v", k.spans)
		}
		if k.within(1, 10); len(k.spans) != 1 {
			t.Fatal("dropped too soon")
		}
		short := keptStream{spans: slices.Clone(k.spans)}
		if short.within(1, 9); len(short.spans) != 0 {
			t.Fatal("the source ends at 8")
		}
		if k.forgetOld(at.Add(keptFor)); len(k.spans) != 0 {
			t.Fatal("one of its frames is an hour old")
		}
	}
}

// The look at a node that opened nothing goes on as well, both where it verifies and where it reads, and says what a fresh one
// says. An install or a round between two looks, or beside one, drops all.
func TestALookThatOpenedNothingGoesOn(t *testing.T) {
	u := newUnopened(t)
	fresh := plain(u.n.planDisk(t.Context(), u.auth, u.hash()))
	var kept planKept
	looks := func(opens int) (planDisk, int) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		opened := 0
		u.disk.look = func(string) error {
			if opened++; opened > opens {
				cancel()
			}
			return ctx.Err()
		}
		defer func() { u.disk.look = nil }()
		return u.n.planDiskFrom(ctx, u.auth, u.hash(), &kept), opened
	}
	through := func() planDisk {
		for n := range 30 {
			d, _ := looks(4)
			if d.all() {
				if n < 3 {
					t.Fatalf("%d looks are enough, which shows nothing", n+1)
				}
				return d
			}
			if !d.onlyLate() {
				t.Fatal(d.doubt())
			}
		}
		t.Fatal("no look gets through")
		return planDisk{}
	}
	if d := plain(through()); !reflect.DeepEqual(d, fresh) {
		t.Fatalf("it goes on %+v\nanew %+v", d, fresh)
	}
	_, again := looks(1000)
	u.c.begins()()
	if _, opened := looks(1000); opened <= again+8 { // the four frames of A, two of B and two words, each at least once
		t.Fatalf("behind a round it opens %d files, and %d before", opened, again)
	}
	u.write(u.at(u.b, 3), ownFrame(t, u.b, 3))
	if d, _ := looks(1000); !d.all() || !reflect.DeepEqual(plain(d), plain(u.n.planDisk(t.Context(), u.auth, u.hash()))) {
		t.Fatalf("a frame more: %+v", d)
	}
	u.flip(u.at(u.a, 2))
	u.must(os.Remove(u.at(u.b, 3)))
	if d, _ := looks(1000); d.all() != true || d.streams[2].through != 2 {
		t.Fatalf("A is the same by its files, and B is shorter: %+v", d)
	}
	kept.now = func() time.Time { return time.Now().Add(keptFor) }
	if d, _ := looks(1000); d.all() || d.onlyLate() {
		t.Fatal("an hour later the damage is not found")
	}
}

// A plan and the facts of D1 share what they learned, and the node that asks hears the whole reason.
func TestPlanAndFactsGoOnFromEachOther(t *testing.T) {
	u := newUnopened(t)
	opened := 0
	u.disk.look = func(string) error { opened++; return nil }
	told := u.facts(u.n).Message(planID(1))
	if !slices.ContainsFunc(told.Blocks, func(b record.FactsBlock) bool { return b.Name == "MISSING(all_origin_retirement)" }) {
		t.Fatalf("the other node does not hear that a successor could not be built here: %+v", told.Blocks)
	}
	first := opened
	opened = 0
	if p, err := u.n.TakeoverPlan(t.Context(), admin.TakeoverPlanRequest{}, PlanOptions{}); err != nil || !p.Found.Slots.All {
		t.Fatal(p, err)
	}
	if opened+16 > first { // eight frames, each to verify and to read
		t.Fatalf("the plan opens %d files behind facts that opened %d", opened, first)
	}
	d := planDisk{streams: []planStream{{err: errPlanTime, unread: 1_234_567}}}
	if s := d.goesOn(); len(s) > record.MaxReportText || !strings.Contains(s, "goes on") || !strings.Contains(s, "1234567") {
		t.Fatalf("%d bytes: %s", len(s), s)
	}
}
