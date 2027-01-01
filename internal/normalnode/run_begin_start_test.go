package normalnode

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// shortInstances lets a journal seal an instance after a few frames, so that there is something to trim.
func shortInstances(c *RoleConfig) {
	j := c.Journals.(*SharedJournals)
	c.Journals = NewSharedJournals(j.backend, segment.OriginLimits{Instance: segment.Limits{Segments: 4, Bytes: 1 << 20}})
}

// begunWorld is a power world with small instances, and with the stores of starts of its three nodes, which a
// recovery gets.
type begunWorld struct {
	*powerWorld
	p [3]*startProver
	d *takeoverDisks
	// given are the nodes whose stores a recovery gets.
	given []int
	done  int // renames
}

func newBegunWorld(t *testing.T, seed uint64) *begunWorld {
	t.Helper()
	w := &begunWorld{powerWorld: newPowerWorldWith(t, seed, vfs.Lose, shortInstances), given: []int{0, 1, 2}}
	look5cOn(w.powerWorld)
	w.d = newTakeoverDisks(w.powerWorld)
	if !w.begin() {
		t.Fatal("dark")
	}
	w.p = w.provers(w.d)
	for _, p := range w.p {
		p.frames = w.ofRunning
	}
	w.hide = func(e *runEvidence) {
		e.Takeovers = w.d
		for _, i := range w.given {
			e.Starts = append(e.Starts, w.p[i].starts)
		}
	}
	return w
}

// ofRunning are the journals of the authority that runs, without a look at those before, which may be trimmed.
func (w *begunWorld) ofRunning(ctx context.Context, a record.NormalAuthority, _ *origintxn.Start, _ uint64) (streamFrames, error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return streamFrames{}, err
	}
	var out streamFrames
	for i, n := range w.nodes {
		l := &diskLook{root: w.disks[i], node: n.launch.Node, authorities: w.lineage}
		if err := l.walk(ctx); err != nil {
			return out, err
		}
		j := origintxn.Journal{Node: n.launch.Node}
		for _, s := range l.streams[hash] {
			frames, _, err := l.frames(ctx, s, segment.OriginLimits{})
			if err != nil {
				return out, err
			}
			j.Frames = append(j.Frames, frames...)
		}
		out.journals = append(out.journals, j)
	}
	return out, nil
}

// turn is one write of C, one transaction and one write of A's own, each answered.
func (w *begunWorld) turn(name string) {
	w.t.Helper()
	if _, effect := w.toldC(w.asksOfC(name)); !effect {
		w.t.Fatal("C's client was not answered")
	}
	if w.done < 3 {
		w.done++
		if !w.work(w.done) {
			w.t.Fatal("no transaction")
		}
	}
	if err := w.published(w.asks(name+" of A"), name+" of A"); err != nil {
		w.t.Fatal(err)
	}
}

// start is a start of A that all nodes proved.
func (w *begunWorld) start() madeStart {
	w.t.Helper()
	m, short, err := w.p[0].makeNext(w.t.Context(), w.authority)
	if err != nil || short != nil {
		w.t.Fatal(err, short)
	}
	for _, x := range w.p[1:] {
		if _, err := x.prove(w.t.Context(), w.authority, m); err != nil {
			w.t.Fatal(err)
		}
	}
	return m
}

func (w *begunWorld) agree(m madeStart, nodes ...int) {
	w.t.Helper()
	for _, i := range nodes {
		if err := w.p[i].starts.Agree(w.t.Context(), m.Digest); err != nil {
			w.t.Fatal(err)
		}
	}
}

// loaded is the start m as the store of C has it.
func (w *begunWorld) loaded(m madeStart) *origintxn.Start {
	w.t.Helper()
	s, _, ok, err := w.p[2].starts.LoadDigest(w.t.Context(), m.Digest)
	if err != nil || !ok {
		w.t.Fatal(ok, err)
	}
	return s
}

// tries keeps nothing of a recovery, so that the next one reads the disks again.
func tries(e *runEvidence) {
	e.Takeovers, e.Keep = nil, func(context.Context, []origintxn.Equivalent) error { return nil }
}

// allOf is what the full replay finds, over journals that nobody trimmed.
func (w *begunWorld) allOf() *runStart {
	w.t.Helper()
	s, err := w.recovered(tries, func(e *runEvidence) { e.Starts = nil })
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

// recovered is what A's roles find for the authority that is to come, over the evidence after edit.
func (w *begunWorld) recovered(edit ...func(*runEvidence)) (*runStart, error) {
	look5cOn(w.powerWorld)
	e, err := w.evidenceNext()
	if err != nil {
		w.t.Fatal(err)
	}
	for _, f := range edit {
		f(&e)
	}
	a := w.nodes[roleA].r.roles
	return a.recoverRuns(w.t.Context(), a.cfg.Journals.(*SharedJournals).limits, w.authority, e)
}

func (w *begunWorld) evidenceNext() (runEvidence, error) {
	w.lineage = append(w.lineage, w.authority)
	defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
	return w.evidence(w.t.Context(), w.authority)
}

func sameHistory(t *testing.T, what string, first, second *runStart) {
	t.Helper()
	got, want := first.history, second.history
	a, b := storage.CopyImage(got.Images()[0].Image), storage.CopyImage(want.Images()[0].Image)
	a.Receipts, b.Receipts = nil, nil
	if !reflect.DeepEqual(a, b) || got.Baseline() != want.Baseline() || got.Generation() != want.Generation() || first.base != second.base {
		t.Fatalf("%s: the successor begins from another history, or counts from %d and not from %d", what, first.base, second.base)
	}
}

// trimmed removes from the journal of stream on its node's disk, and from the copy on disk copies, if there is one, all
// whole instances that end below the frame through, as retention.Trim does: that frame stays. With torn, the
// power was cut in the last of them, and one of its frames is still there. It returns how many frames are gone.
func (w *begunWorld) trimmed(role int, stream record.OriginStream, through uint64, copies int, torn bool) uint64 {
	w.t.Helper()
	dirs := map[string]*vfs.Simulator{segment.OriginDirectory(stream): w.disks[role]}
	if copies >= 0 {
		dirs[copyDirectory(stream)] = w.disks[copies]
	}
	return w.trimmedIn(dirs, role, stream, through, torn)
}

// trimmedIn is trimmed for these directories. The journal on the disk of role says what an instance is.
func (w *begunWorld) trimmedIn(dirs map[string]*vfs.Simulator, role int, stream record.OriginStream, through uint64, torn bool) uint64 {
	w.t.Helper()
	ctx := w.t.Context()
	src, err := segment.OpenRollingOriginSource(ctx, w.disks[role], stream, segment.OriginLimits{})
	if err != nil {
		w.t.Fatal(err)
	}
	below := slices.DeleteFunc(src.Instances(), func(i segment.OriginInstance) bool { return !i.Sealed || i.Last >= through })
	if len(below) == 0 {
		return 0
	}
	last := below[len(below)-1]
	sealed, err := src.SealedInstance(ctx, last.Index)
	if err != nil {
		w.t.Fatal(err)
	}
	cursor, err := src.Cursor(ctx, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	var ref record.NormalRef
	for ref.Sequence < last.Last {
		if _, ref, err = cursor.Next(ctx); err != nil {
			w.t.Fatal(err)
		}
	}
	release := ref
	release.Stream.Journal, release.Kind = sim.UUID(1, "a later journal"), record.NormalSourceReleaseKind
	anchor, err := segment.EncodeOriginAnchor(segment.OriginAnchor{Index: uint64(last.Index) + 1, First: last.Last + 1, LastHash: ref.SHA256, //nolint:gosec // small
		PreviousSeal: sha256.Sum256(sealed.Seal), Basis: segment.AnchorRelease, Ref: release, Checkpoint: record.Hash{1}})
	if err != nil {
		w.t.Fatal(err)
	}
	for dir, disk := range dirs {
		names, err := journalFiles(ctx, disk, dir)
		if err != nil {
			w.t.Fatal(err)
		}
		for _, name := range names {
			gone := false
			var n uint64
			if _, err := fmt.Sscanf(name, "s%020d.hfsn", &n); err == nil {
				gone = n <= last.Last && (!torn || n != last.First+1)
			} else if i := uint64(0); strings.HasSuffix(name, ".seal") {
				if _, err := fmt.Sscanf(name[1:], "%020d.seal", &i); err != nil {
					w.t.Fatal(name, err)
				}
				gone = i < uint64(last.Index) || i == uint64(last.Index) && !torn //nolint:gosec // small
			}
			if gone {
				if err := disk.Unlink(ctx, dir+"/"+name); err != nil {
					w.t.Fatal(err)
				}
			}
		}
		w.put(disk, dir+"/"+segment.OriginAnchorName(uint64(last.Index)+1), anchor) //nolint:gosec // small
	}
	return last.Last
}

func (w *begunWorld) put(disk *vfs.Simulator, name string, data []byte) {
	w.t.Helper()
	ctx := w.t.Context()
	f, err := disk.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := f.WriteAt(ctx, data, 0); err != nil {
		w.t.Fatal(err)
	}
	if err := errors.Join(f.Sync(ctx), f.Close(), disk.SyncDir(ctx, path.Dir(name))); err != nil {
		w.t.Fatal(err)
	}
}

// copied gives the disk of role to a copy of stream, with its seals, as a replica has it: that one seals only with the next frame in its
// hand, and the origin can have been cut off before that frame.
func (w *begunWorld) copied(role int, stream record.OriginStream, from int) {
	w.t.Helper()
	ctx, at := w.t.Context(), ""
	for _, part := range strings.Split(copyDirectory(stream), "/") {
		at = path.Join(at, part)
		if err := w.disks[role].Mkdir(ctx, at, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			w.t.Fatal(err)
		}
	}
	entries, err := readEntries(ctx, w.disks[from], segment.OriginDirectory(stream))
	if err != nil {
		w.t.Fatal(err)
	}
	for _, e := range entries {
		f, err := w.disks[from].Open(ctx, segment.OriginDirectory(stream)+"/"+e.Name, os.O_RDONLY, 0)
		if err != nil {
			w.t.Fatal(err)
		}
		raw := make([]byte, e.Info.Size)
		if _, err := f.ReadAt(ctx, raw, 0); err != nil {
			w.t.Fatal(err)
		}
		_ = f.Close()
		if strings.HasSuffix(e.Name, ".seal") && !slices.ContainsFunc(entries, func(o vfs.Entry) bool {
			return strings.HasSuffix(o.Name, ".hfsn") && fileNumber(o.Name) > binary.BigEndian.Uint64(raw[32:])
		}) {
			continue
		}
		w.put(w.disks[role], at+"/"+e.Name, raw)
	}
}

// trimAt trims each journal of the start's authority below its cut, and B's copies of the others' journals with them.
func (w *begunWorld) trimAt(s *origintxn.Start, torn bool) {
	w.t.Helper()
	some := map[record.UUID]bool{}
	for _, c := range s.Checkpoint.Manifest.Sources {
		role := slices.IndexFunc(w.nodes[:], func(n *simNode) bool { return n.launch.Node == c.Stream.Origin })
		copies := -1
		if role != roleB {
			if _, err := w.disks[roleB].Stat(w.t.Context(), copyDirectory(c.Stream)); err != nil {
				w.copied(roleB, c.Stream, role)
			}
			copies = roleB
		}
		if w.trimmed(role, c.Stream, c.Through, copies, torn) > 0 {
			some[c.Stream.Origin] = true
		}
	}
	if !some[w.nodes[roleA].launch.Node] || !some[w.nodes[roleC].launch.Node] {
		w.t.Fatalf("nothing was trimmed at A or at C: %v", some)
	}
}

// without takes every frame of an authority from the disks.
func (w *begunWorld) without(a record.NormalAuthority) {
	w.t.Helper()
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		w.t.Fatal(err)
	}
	for i, n := range w.nodes {
		l := &diskLook{root: w.disks[i], node: n.launch.Node, authorities: []record.NormalAuthority{a, w.lineage[1]}}
		if err := l.walk(w.t.Context()); err != nil {
			w.t.Fatal(err)
		}
		dirs := []string{}
		for _, s := range l.streams[hash] {
			dirs = append(dirs, segment.OriginDirectory(s))
		}
		for s := range l.copies {
			if s.Epoch == a.Volumes[0].Epoch {
				dirs = append(dirs, copyDirectory(s))
			}
		}
		for _, dir := range dirs {
			names, err := journalFiles(w.t.Context(), w.disks[i], dir)
			if err != nil {
				w.t.Fatal(err)
			}
			for _, name := range names {
				if err := w.disks[i].Unlink(w.t.Context(), dir+"/"+name); err != nil {
					w.t.Fatal(err)
				}
			}
		}
	}
}

// All journals and copies are trimmed below the start on which the nodes agreed, and A loses its power, or A and B. The recovery
// begins at it, though one node alone may know that all agreed, and has the history of the full replay. The next
// authority runs on, its nodes agree on a start of its own, that is trimmed at too, and it is taken over as well.
func TestARecoveryBeginsAtTheAgreedStart(t *testing.T) {
	for _, torn := range []bool{false, true} {
		for knows := range 3 {
			t.Run(fmt.Sprintf("torn %v, node %d knows", torn, knows), func(t *testing.T) {
				t.Parallel()
				both := knows != 1 // else B lives on, and has what it sealed
				w := newBegunWorld(t, 671)
				w.turn("write one")
				w.turn("write two")
				one := w.start()
				w.turn("write three")
				w.start() // nobody noted that all have it
				w.turn("write four")
				w.agree(one, knows)
				w.cut(both)
				want := w.allOf()
				w.trimAt(w.loaded(one), torn)

				w.given = nil
				if a := w.nodes[roleA].r; !errors.Is(w.lookInstall(w.authority), errNoStart) || !errors.Is(a.Ready(), ErrNotReady) {
					t.Fatalf("an install without a start: %v", a.Ready())
				}
				if _, err := w.recovered(); !errors.Is(err, errNoStart) || !errors.Is(err, fsapi.Unavailable) || errors.Is(err, ErrEarlierData) {
					t.Fatalf("without a start: %v", err)
				}
				w.given = []int{0, 1, 2}
				got, err := w.recovered()
				if err != nil {
					t.Fatal(err)
				}
				sameHistory(t, "the first takeover", got, want)
				if !w.begin() {
					t.Fatal("dark")
				}
				look5cOn(w.powerWorld)
				w.after(3)
				w.turn("write five")
				w.turn("write six")
				two := w.start()
				w.turn("write seven")
				w.agree(two, knows)
				w.cut(both)
				if got, err = w.recovered(tries); err != nil {
					t.Fatal(err)
				}
				w.trimAt(w.loaded(two), torn)
				again, err := w.recovered()
				if err != nil {
					t.Fatal(err)
				}
				sameHistory(t, "the second takeover", again, got)
				w.without(w.lineage[0])
				if again, err = w.recovered(); err != nil { // as it is kept now
					t.Fatal(err)
				}
				sameHistory(t, "the second takeover again", again, got)
				if again, err = w.recovered(tries); err != nil {
					t.Fatal(err)
				}
				sameHistory(t, "without any frame of the first authority", again, got)
				w.finish()
			})
		}
	}
}

// A takeover that was begun at one start goes on from it, though the nodes agreed on a later one meanwhile: the
// evidence that is kept is that of the first try. Trimmed above the start that is known, nothing is recovered.
func TestATakeoverGoesOnFromTheStartItBeganAt(t *testing.T) {
	w := newBegunWorld(t, 672)
	w.turn("write one")
	w.turn("write two")
	one := w.start()
	w.turn("write three")
	two := w.start()
	w.turn("write four")
	w.agree(one, 0, 1, 2)
	w.cut(true)
	want := w.allOf()
	w.trimAt(w.loaded(one), false)
	first, err := w.recovered() // it keeps the evidence, and the node dies before the install
	if err != nil {
		t.Fatal(err)
	}
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		t.Fatal(err)
	}
	if kept, ok, err := w.d.Load(t.Context(), hash); err != nil || !ok || kept.Start != one.Digest {
		t.Fatalf("the takeover that is kept begins at %x, not at %x: %v %v", kept.Start[:4], one.Digest[:4], ok, err)
	}
	w.agree(two, 1)
	again, err := w.recovered()
	if err != nil {
		t.Fatal(err)
	}
	sameHistory(t, "the second try", again, want)
	sameHistory(t, "the second try against the first", again, first)
	w.given = nil
	if _, err := w.recovered(); !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "WAITING(start)") {
		t.Fatalf("no store has the start: %v", err)
	}

	w.given = []int{0} // A knows only of the first start
	w.trimAt(w.loaded(two), false)
	if _, err := w.recovered(tries); !errors.Is(err, errNoStart) {
		t.Fatalf("a journal that was trimmed above the start: %v", err)
	}
	w.given = []int{0, 1}
	from2, err := w.recovered(tries)
	if err != nil {
		t.Fatal(err)
	}
	sameHistory(t, "from the second start", from2, want)
}

// fakeStarts is a store that says what a test wants.
type fakeStarts struct {
	at    keepstore.KeptStart
	ok    bool
	start *origintxn.Start
	err   error
}

func (f fakeStarts) Agreed() (keepstore.KeptStart, bool) { return f.at, f.ok }

func (f fakeStarts) KeptIn(record.Hash) ([]keepstore.KeptStart, error) {
	return nil, errors.New("not asked for")
}

func (f fakeStarts) LoadDigest(_ context.Context, d record.Hash) (*origintxn.Start, []storage.Snapshot, bool, error) {
	if f.err != nil || f.start == nil || f.start.Digest != d {
		return nil, nil, false, f.err
	}
	return f.start, nil, true, nil
}

// The last agreed start is by the order of the authorities, and then of the slots, and it is read from whoever can.
func TestTheLastAgreedStartOfAllNodes(t *testing.T) {
	old := testAuthority(t)
	next := lookNext(old)
	hash := func(a record.NormalAuthority) record.Hash {
		h, err := record.NormalAuthorityHash(a)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	at := func(a record.NormalAuthority, serial uint64, digest byte) fakeStarts {
		d := record.Hash{digest}
		return fakeStarts{at: keepstore.KeptStart{Authority: hash(a), Serial: serial, Digest: d}, ok: true, start: &origintxn.Start{Digest: d}}
	}
	broken := at(next, 3, 5)
	broken.start, broken.err = nil, errors.New("unreadable")
	for name, c := range map[string]struct {
		all  []keptStarts
		want byte
		err  error
		says string
	}{
		"no store":                           {},
		"nothing agreed":                     {all: []keptStarts{fakeStarts{}, fakeStarts{}}},
		"the later slot":                     {all: []keptStarts{at(old, 7, 1), at(old, 9, 2), fakeStarts{}}, want: 2},
		"the later authority":                {all: []keptStarts{at(next, 3, 3), at(old, 9, 2)}, want: 3},
		"the same twice":                     {all: []keptStarts{at(next, 3, 3), at(next, 3, 3)}, want: 3},
		"two at one slot":                    {all: []keptStarts{at(next, 3, 3), at(next, 3, 4)}, err: fsapi.Stale, says: "two starts"},
		"of an unknown authority":            {all: []keptStarts{at(lookNext(next), 3, 3)}, err: fsapi.Stale, says: "does not name"},
		"one cannot be read, another can":    {all: []keptStarts{broken, at(next, 3, 5)}, want: 5},
		"the one that has it cannot be read": {all: []keptStarts{broken, at(old, 3, 1)}, err: fsapi.Unavailable, says: "unreadable"},
	} {
		s, _, err := runEvidence{Predecessors: []record.NormalAuthority{old, next}, Starts: c.all}.agreedStart(t.Context())
		switch {
		case !errors.Is(err, c.err) || err != nil && !strings.Contains(err.Error(), c.says):
			t.Errorf("%s: %v", name, err)
		case (s == nil) != (c.want == 0) || s != nil && s.Digest != (record.Hash{c.want}):
			t.Errorf("%s: %+v", name, s)
		}
	}
}
