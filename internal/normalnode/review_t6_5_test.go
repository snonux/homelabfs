package normalnode

// Independent review of T6 step 5: what a node says of its frames in D4 and C2
// (docs/spec/Takeover/12-participant-messages.md, "What a node says of its frames").
// A test with "Shows" in its name passes while its finding is open.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

type reviewKind int

const (
	reviewEmpty reviewKind = iota
	reviewFrames
	reviewTrimmed
	reviewTorn
	reviewRotten
	reviewKinds
)

// reviewModel is what the disk holds, kept beside it.
type reviewModel struct {
	last    map[record.OriginStream]uint64
	trimmed map[record.OriginStream]bool
	bad     bool
}

func (m *reviewModel) put(t *testing.T, disk *syncDisk, s record.OriginStream, kind reviewKind, r *rand.Rand) {
	t.Helper()
	n := uint64(1 + r.IntN(8))
	switch kind {
	case reviewEmpty:
		writeJournal(t, disk, s, 0)
	case reviewFrames:
		writeJournal(t, disk, s, n)
		m.last[s] = n
	case reviewTrimmed:
		writeJournal(t, disk, s, 3)
		trimAll(t, disk, s)
		m.trimmed[s] = true
	case reviewTorn:
		writeJournal(t, disk, s, n-1)
		tear(t, disk, s, n)
		m.bad = true
	case reviewRotten:
		writeJournal(t, disk, s, n)
		rot(t, disk, s, 1+uint64(r.IntN(int(n))))
		m.bad = true
	}
}

// rot changes one byte in the middle of frame n.
func rot(t *testing.T, disk *syncDisk, s record.OriginStream, n uint64) {
	t.Helper()
	f, err := disk.Open(t.Context(), fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(s), n), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1)
	at := int64(len(ownFrame(t, s, n)) / 2)
	if _, err := f.ReadAt(t.Context(), b, at); err != nil {
		t.Fatal(err)
	}
	b[0] ^= 0x40
	if _, err := f.WriteAt(t.Context(), b, at); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// Random disks: two volumes, up to five journals in each, whole, empty, trimmed, torn or rotten,
// beside journals of another epoch, configuration, generation and node, which must never count.
// "There is none" needs a disk on which no journal of this authority ever had a frame.
func TestReviewT65RandomDisks(t *testing.T) {
	seen := map[string]int{}
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 65))
		disk := newSyncDisk(t)
		m := &reviewModel{last: map[record.OriginStream]uint64{}, trimmed: map[record.OriginStream]bool{}}
		a := testAuthorityValue()
		second := a.Volumes[0]
		second.Volume, second.Generation, second.Configuration = id(23), id(24), id(25)
		a.Volumes = append(a.Volumes, second)
		l := streamLedger{NewSharedJournals(disk, sharedLimits), a, id(2), id(50)}

		foreign, used := false, map[record.OriginStream]bool{}
		for _, v := range a.Volumes {
			base := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: id(2)}
			for range r.IntN(4) {
				s := base
				s.Journal = id(byte(60 + r.IntN(100)))
				if used[s] || s.Journal == id(99) { // trimAll names 99 as a later one
					continue
				}
				used[s] = true
				kind := reviewKind(r.IntN(int(reviewKinds)))
				if kind >= reviewTorn && r.IntN(4) > 0 { // else hardly a disk is whole
					kind = reviewKind(r.IntN(int(reviewTorn)))
				}
				m.put(t, disk, s, kind, r)
			}
			for i, change := range []func(*record.OriginStream){
				func(s *record.OriginStream) { s.Epoch++ },
				func(s *record.OriginStream) { s.Configuration = id(201) },
				func(s *record.OriginStream) { s.Generation = id(202) },
				func(s *record.OriginStream) { s.Origin = id(3) },
			} {
				if seed%2 == 0 && r.IntN(2) == 0 {
					s := base
					s.Journal = id(byte(210 + i))
					change(&s)
					writeJournal(t, disk, s, 2)
					foreign = true
				}
			}
		}
		// This launch's own journals, open and perhaps without a frame yet.
		var own []record.OriginStream
		for _, v := range a.Volumes {
			if r.IntN(3) > 0 {
				continue
			}
			s := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: id(2), Journal: id(50)}
			j, err := l.journals.Journal(t.Context(), s)
			if err != nil {
				t.Fatal(err)
			}
			own = append(own, s)
			for n := uint64(1); n <= uint64(r.IntN(5)); n++ {
				if _, err := j.Append(t.Context(), ownFrame(t, s, n)); err != nil {
					t.Fatal(err)
				}
				m.last[s] = n
			}
		}

		ref, state, err := l.Last(t.Context())
		var want *record.OriginStream
		for i := range own { // the last of this launch's own that has a frame
			if m.last[own[i]] > 0 {
				want = &own[i]
			}
		}
		if want == nil {
			var all []record.OriginStream
			for s := range m.last {
				all = append(all, s)
			}
			slices.SortFunc(all, compareStreams)
			if len(all) > 0 {
				want = &all[len(all)-1]
			}
		}
		result := ""
		switch {
		case m.bad:
			result = "damaged"
			if err == nil || ref != nil || state != 0 {
				t.Fatalf("seed %d: %+v, state %d, over a damaged journal", seed, ref, state)
			}
		case want != nil:
			result = "named"
			if err != nil || state != participant.HasLast || ref.Stream != *want || ref.Sequence != m.last[*want] {
				t.Fatalf("seed %d: %+v, state %d, %v; want frame %d of %+v", seed, ref, state, err, m.last[*want], *want)
			}
		case len(m.trimmed) > 0:
			result = "trimmed"
			if !errors.Is(err, errTrimmed) || ref != nil || state != 0 {
				t.Fatalf("seed %d: %+v, state %d, %v over trimmed journals only", seed, ref, state, err)
			}
		default:
			result = "none"
			if foreign {
				result = "none beside others"
			}
			if err != nil || state != participant.NoLast || ref != nil {
				t.Fatalf("seed %d: %+v, state %d, %v; nothing was ever written", seed, ref, state, err)
			}
		}
		seen[result]++
		// Asked again by the next launch, an answer without a frame of this launch stays the same,
		// also after a power cut. (The damage and the trims of this test are not synced.)
		if !m.bad && len(m.trimmed) == 0 {
			disk.Crash()
		}
		next := streamLedger{NewSharedJournals(disk, sharedLimits), a, id(2), id(51)}
		again, nextState, nextErr := next.Last(t.Context())
		if (err == nil) != (nextErr == nil) || state != nextState || ref != nil && len(own) == 0 && *again != *ref {
			t.Fatalf("seed %d: %+v, %d, %v; after a power cut %+v, %d, %v", seed, ref, state, err, again, nextState, nextErr)
		}
	}
	for _, k := range []string{"damaged", "named", "trimmed", "none", "none beside others"} {
		if seen[k] == 0 {
			t.Fatalf("no disk of kind %q: %v", k, seen)
		}
	}
	t.Log(seen)
}

// Finding 33: the frame that is named can be of a journal older than the one with everything that
// others have acknowledged. The first launch wrote one frame in journal 90, the second five in
// journal 60. The third names the one of the first.
func TestReviewT65ShowsAnOlderJournalNamed(t *testing.T) {
	disk := newSyncDisk(t)
	writeJournal(t, disk, earlierJournal(id(90)), 1)
	writeJournal(t, disk, earlierJournal(id(60)), 5)
	ledgerOn(disk).wantLast(t, "two earlier launches", id(90), 1)
}

// Finding 34: what was set aside or lost as a whole is not looked for, and the answer is "there is
// none" over frames that were durable and that others can hold.
func TestReviewT65ShowsNoneOverFramesSetAside(t *testing.T) {
	none := func(t *testing.T, l streamLedger) {
		t.Helper()
		if ref, state, err := l.Last(t.Context()); err != nil || ref != nil || state != participant.NoLast {
			t.Fatalf("%+v, state %d, %v", ref, state, err)
		}
	}
	t.Run("a whole journal in divergent-evidence", func(t *testing.T) {
		disk, s := newSyncDisk(t), earlierJournal(id(60))
		writeJournal(t, disk, s, 2)
		ledgerOn(disk).wantLast(t, "before", id(60), 2)
		var refs []record.NormalRef
		for n := uint64(1); n <= 2; n++ {
			ref, err := record.NormalReference(ownFrame(t, s, n))
			if err != nil {
				t.Fatal(err)
			}
			refs = append(refs, ref)
		}
		if _, err := segment.QuarantineOriginSuffix(t.Context(), disk, s, segment.SuffixQuarantine{Limits: sharedLimits, From: 1, Frames: refs,
			Authorize: func(context.Context, []record.NormalRef, *record.TornTail) error { return nil }}); err != nil {
			t.Fatal(err)
		}
		if !exists(disk, segment.SuffixEvidencePath(refs[1])) {
			t.Fatal("the evidence is not there")
		}
		none(t, ledgerOn(disk))
	})
	t.Run("the journal directory is gone", func(t *testing.T) {
		disk, s := newSyncDisk(t), earlierJournal(id(60))
		writeJournal(t, disk, s, 2)
		if err := disk.Rename(t.Context(), "origin-v3", "origin-v3.old"); err != nil {
			t.Fatal(err)
		}
		none(t, ledgerOn(disk))
	})
}

// A directory that exists and cannot be read is no absence, whatever the error is.
type deniedDirs struct {
	*syncDisk
	err error
}

func (d deniedDirs) OpenDir(context.Context, string) (vfs.Dir, error) { return nil, d.err }

// A first write with an uncertain end, on C. This launch gives no answer at all. The next one,
// with and without a power cut between, gives the one that is on the disk, and a further power cut
// does not change it.
func TestReviewT65UncertainFirstWriteThenANewStart(t *testing.T) {
	seen := map[participant.LastState]int{}
	for step := 1; step <= 6; step++ {
		for _, cut := range []bool{false, true} {
			disk := newSyncDisk(t)
			l := ledgerOn(disk)
			j, err := l.journals.Journal(t.Context(), earlierJournal(id(50)))
			if err != nil {
				t.Fatal(err)
			}
			disk.failAt = disk.syncs + step
			_, werr := j.Append(t.Context(), ownFrame(t, j.Stream(), 1))
			disk.failAt = 0
			if werr == nil {
				l.wantLast(t, "the write ended before the failure", id(50), 1)
				continue
			}
			l.wantError(t, "an uncertain write", errUncertainWrite)
			if _, _, err := l.Preserve(t.Context()); !errors.Is(err, errUncertainWrite) {
				t.Fatalf("D4 after an uncertain write: %v", err)
			}
			if cut {
				disk.Crash()
			}
			var first *record.NormalRef
			var state participant.LastState
			for i := range 3 {
				next := streamLedger{NewSharedJournals(disk, sharedLimits), l.authority, l.node, id(byte(51 + i))}
				ref, s, err := next.Last(t.Context())
				if err != nil {
					state = 99 // a torn end: a person
					break
				}
				if i > 0 && (s != state || (ref == nil) != (first == nil) || ref != nil && *ref != *first) {
					t.Fatalf("sync %d, cut %v: %+v, then %+v after a power cut", step, cut, first, ref)
				}
				first, state = ref, s
				disk.Crash()
			}
			seen[state]++
		}
	}
	t.Log(seen)
	if seen[participant.HasLast]+seen[participant.NoLast] == 0 {
		t.Fatal("no uncertain write was looked at by a later launch")
	}
}

// While a checkpoint writer goes on, over many rolls, an answer is never older than what had
// returned before the question, is always the exact frame, and never "none" or an error.
func TestReviewT65AnswersBesideAWriter(t *testing.T) {
	disk := newSyncDisk(t)
	l := ledgerOn(disk)
	j, err := l.journals.Journal(t.Context(), earlierJournal(id(50)))
	if err != nil {
		t.Fatal(err)
	}
	const frames = 120
	var wg sync.WaitGroup
	done := make(chan struct{})
	write := func(n uint64) {
		if err := j.Exclusive(t.Context(), func() error { _, err := j.Append(t.Context(), ownFrame(t, j.Stream(), n)); return err }); err != nil {
			t.Error(err)
		}
	}
	write(1)
	wg.Go(func() {
		defer close(done)
		for n := uint64(2); n <= frames; n++ {
			write(n)
		}
	})
	for range 3 {
		wg.Go(func() {
			for {
				before := j.Next() - 1
				ref, state, err := l.Last(t.Context())
				if err != nil || state != participant.HasLast || ref.Sequence < before || ref.Sequence > j.Next()-1 {
					t.Errorf("asked after frame %d: %+v, state %d, %v", before, ref, state, err)
					return
				}
				if want, err := record.NormalReference(ownFrame(t, j.Stream(), ref.Sequence)); err != nil || *ref != want {
					t.Errorf("%+v is not frame %+v (%v)", *ref, want, err)
					return
				}
				select {
				case <-done:
					return
				case <-time.After(time.Millisecond):
				}
			}
		})
	}
	wg.Wait()
	l.wantLast(t, "at the end", id(50), frames)
}

// The real trims of B, of its own and of an earlier stream, with the release frames and seals that
// the daemon writes: after each the ledger names what a read of the files finds last.
func TestReviewT65AfterRealTrims(t *testing.T) {
	w := newTrimWorld(t, 365)
	check := func(why string, journal record.UUID) {
		t.Helper()
		js := NewSharedJournals(w.disks[roleB], trimLimits)
		// The own journal of the running launch counts as an earlier one for the ledger of the next.
		l := streamLedger{js, w.w.authority, w.w.nodes[roleB].launch.Node, id(251)}
		ref, state, err := l.Last(t.Context())
		if err != nil || state != participant.HasLast {
			t.Fatalf("%s: %+v, state %d, %v", why, ref, state, err)
		}
		// What the segment package reads for each journal, against a scan of the files.
		all, err := js.Earlier(t.Context(), w.w.authority, l.node, id(251))
		if err != nil || len(all) < 2 {
			t.Fatalf("%s: %d journals, %v", why, len(all), err)
		}
		for _, j := range all {
			got, err := j.LastFrame(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			want, err := w.lastOf(t.Context(), j.Stream())
			if err != nil || got == nil || want == nil || *got != *want {
				t.Fatalf("%s: journal %s: %+v, the files say %+v (%v)", why, j.Stream().Journal, got, want, err)
			}
		}
		if want := all[len(all)-1].Stream().Journal; ref.Stream.Journal != want || journal.Valid() && journal != want {
			t.Fatalf("%s: named %s, want %s", why, ref.Stream.Journal, want)
		}
	}
	check("before", record.UUID{})
	w.finish(w.kind(kindOwn))
	check("own stream trimmed", record.UUID{})
	w.finish(w.kind(kindEarlier))
	check("earlier stream trimmed", record.UUID{})
}

// reviewJournals gives the roles the source of a SharedJournals, and refuses the append number
// refuse without writing it, as a full stream does.
type reviewJournals struct {
	*SharedJournals
	refuse, appends int
	refused         *record.NormalRef
}

func (r *reviewJournals) Open(ctx context.Context, s record.OriginStream) (origin.Source, uint64, error) {
	src, next, err := r.SharedJournals.Open(ctx, s)
	return &reviewSource{src, r}, next, err
}

type reviewSource struct {
	origin.Source
	r *reviewJournals
}

func (s *reviewSource) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	if s.r.appends++; s.r.appends == s.r.refuse {
		if ref, err := record.NormalReference(frame); err == nil {
			s.r.refused = &ref
		}
		return record.NormalRef{}, segment.ErrNoRoom
	}
	return s.Source.Append(ctx, frame)
}

// reviewCarrier looks at everything that a node sends. A frame of the sender's own stream, or a word
// that one is durable, may go out only when a new launch after a power cut would still find it.
type reviewCarrier struct {
	carrier
	look func(what string, ref record.NormalRef)
}

func (c reviewCarrier) frame(what string, raw []byte) {
	if ref, err := record.NormalReference(raw); err == nil {
		c.look(what, ref)
	}
}

func (c reviewCarrier) Grant(ctx context.Context, to record.Launch, raw []byte) error {
	c.frame("grant", raw)
	return c.carrier.Grant(ctx, to, raw)
}

func (c reviewCarrier) Selected(ctx context.Context, to record.Launch, raw []byte) error {
	c.frame("selection", raw)
	return c.carrier.Selected(ctx, to, raw)
}

func (c reviewCarrier) Data(ctx context.Context, to record.Launch, raw []byte) error {
	c.frame("data", raw)
	return c.carrier.Data(ctx, to, raw)
}

func (c reviewCarrier) Reply(ctx context.Context, to record.Launch, r record.RequestReply) error {
	if r.Grant != nil {
		c.look("reply", *r.Grant)
	}
	return c.carrier.Reply(ctx, to, r)
}

func (c reviewCarrier) Published(ctx context.Context, to record.Launch, p record.Published) error {
	for _, ref := range []record.NormalRef{p.Grant, p.Result, p.Selected.Certificate, p.Visible.Certificate} {
		c.look("published", ref)
	}
	return c.carrier.Published(ctx, to, p)
}

func (c reviewCarrier) Control(ctx context.Context, to record.Launch, m record.NormalControl) error {
	if d, ok := m.Payload.(record.Durable); ok {
		c.look("DURABLE", d.Last)
	}
	return c.carrier.Control(ctx, to, m)
}

// Is a word about a frame that is not on the disk really sent to nobody? One write goes through all
// roles, again and again, and each time another append of A or C finds no room. Whatever a node sends
// about a frame of its own stream, its journal has that frame, synced. Only the bytes of a fragment
// go out earlier, as part 12 says.
func TestReviewT65NothingUnsyncedIsTold(t *testing.T) {
	kinds, refused := map[string]int{}, map[uint16]int{}
	for _, full := range []int{roleA, roleC} {
		for refuse := 0; refuse < 12; refuse++ {
			var shared [roles]*reviewJournals
			var w *simWorld
			var mu sync.Mutex
			w, b := newRoleWorldWith(t, 7, func(role int, c *RoleConfig) {
				shared[role] = &reviewJournals{SharedJournals: NewSharedJournals(newSyncDisk(t), sharedLimits)}
				if role == full {
					shared[role].refuse = refuse
				}
				c.Journals = shared[role]
				c.Carrier = reviewCarrier{c.Carrier.(carrier), func(what string, ref record.NormalRef) {
					mu.Lock()
					defer mu.Unlock()
					j := shared[role].opened(ref.Stream)
					if j == nil {
						return // of another node
					}
					kinds[what]++
					if j.Next() > ref.Sequence {
						if raw, err := j.Read(context.Background(), ref); err != nil {
							t.Errorf("role %d, append %d of role %d refused: %s of %+v, which its journal has not: %v (%d bytes)", role, refuse, full, what, ref, err, len(raw))
						}
						return
					}
					if ref.Kind != record.NormalFragmentKind || what != "data" {
						t.Errorf("role %d, append %d of role %d refused: %s of %+v, which is not synced", role, refuse, full, what, ref)
					}
				}}
			})
			w.install()
			b.connectAll()
			q, p := b.claim(roleC, "file")
			b.request(q, p)
			for n := 0; len(b.queue) > 0 && n < 200; n++ {
				f := b.queue[0]
				b.queue = b.queue[1:]
				_ = f() // a refused append ends in an error, and the rest goes on
			}
			if r := shared[full].refused; r != nil {
				refused[r.Kind]++
			}
			// D4 and C2 after it: nothing pending, and the last frame is the last one written.
			for role, n := range w.nodes {
				l := streamLedger{shared[role].SharedJournals, w.authority, n.launch.Node, n.r.roles.cfg.Journal}
				l.wantEmpty(t, "after a refused append")
				ref, state, err := l.Last(t.Context())
				j := shared[role].opened(originStream(w.authority, n.launch.Node, n.r.roles.cfg.Journal))
				if err != nil || state == participant.HasLast && ref.Sequence != j.Next()-1 || state == participant.NoLast && j != nil && j.Next() != 1 {
					t.Fatalf("role %d: %+v, state %d, %v", role, ref, state, err)
				}
			}
		}
	}
	t.Log("sent:", kinds, "refused by kind:", refused)
	if refused[record.NormalAcceptanceKind] == 0 || refused[record.NormalGrantKind] == 0 || kinds["DURABLE"] == 0 {
		t.Fatalf("the run met too little: %v, %v", kinds, refused)
	}
}

// Every error of the listing but "not there" is no answer.
func TestReviewT65UnreadableRootIsNoAbsence(t *testing.T) {
	for _, e := range []error{fs.ErrPermission, errInjected} {
		disk := newSyncDisk(t)
		writeJournal(t, disk, earlierJournal(id(60)), 2)
		l := ledgerOn(deniedDirs{disk, e})
		l.wantError(t, "an unreadable directory", e)
	}
}
