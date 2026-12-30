package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// What A serves for outstanding requests while its producer goes on.

// opens tells of each file of the closure store that is opened.
type opens struct {
	segment.Backend
	mu    sync.Mutex
	names []string
	hook  func(name string)
}

func (o *opens) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	if i := strings.LastIndexByte(name, '/'); strings.HasPrefix(name, "closure-v3/") {
		o.mu.Lock()
		o.names = append(o.names, name[i+1:])
		if o.hook != nil {
			o.hook(name[i+1:])
		}
		o.mu.Unlock()
	}
	return o.Backend.Open(ctx, name, flags, mode)
}

func (o *opens) take() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	names := o.names
	o.names = nil
	return names
}

// requestedNet is A with five checkpoints, each the predecessor of the next one, and no policy by
// capacity.
func requestedNet(t *testing.T) (*catchUpTransport, *opens, []record.Hash) {
	t.Helper()
	b := newBigHolderNet(t)
	b.slow(0)
	d := []record.Hash{b.d}
	for range 4 {
		d = append(d, b.supersede(t))
	}
	c := b.tr[roleA].catchUp
	o := &opens{Backend: c.journals.backend}
	c.journals = NewSharedJournals(o, trimLimits)
	c.roles.runs, c.roles.Resync = nil, true
	return b.tr[roleA], o, d
}

func askHolder(t *testing.T, tr *catchUpTransport, d record.Hash, part receiver.StagePart) receiver.StageCode {
	t.Helper()
	req := receiver.StageRequest{Checkpoint: d, Part: part, Count: 1}
	if part != receiver.PartManifest {
		raw, err := readDiskFile(t.Context(), tr.catchUp.journals.backend, storeFile(must1(tr.catchUp.repl.installedAt()), "manifest", d), record.MaxFrame)
		if err != nil {
			t.Fatal(err)
		}
		m, err := record.DecodeClosureCheckpoint(raw)
		if err != nil {
			t.Fatal(err)
		}
		req.Artifact = m.Baseline.Name
	}
	return tr.holdPiece(t.Context(), req, func() bool { return true }).Code
}

func must1(a record.NormalAuthority, _ record.Hash, _ uint64, _ bool) record.NormalAuthority {
	return a
}

// A checkpoint that a request names is served whole when CURRENT has moved on, and of its
// predecessor the manifest. Nothing else is, and not any more when the request is over.
func TestAHolderServesWhatARequestNames(t *testing.T) {
	t.Parallel()
	tr, _, d := requestedNet(t)
	_, _, generation, _ := tr.catchUp.repl.installedAt()
	note := &tr.catchUp.follow.requested
	expect := func(when string, i int, manifest, chunk receiver.StageCode) {
		t.Helper()
		if m, c := askHolder(t, tr, d[i], receiver.PartManifest), askHolder(t, tr, d[i], receiver.PartChunk); m != manifest || c != chunk {
			t.Errorf("%s, checkpoint %d: manifest %d, chunk %d", when, i, m, c)
		}
	}
	const ok, none, busy = receiver.StageOK, receiver.StageNotHeld, receiver.StageBusy
	expect("before the first scan", 1, busy, busy)
	expect("before the first scan", 4, ok, ok)
	note.note(generation, nil)
	expect("without a request", 1, none, none)
	expect("without a request", 3, ok, none)
	note.note(generation, []record.Hash{d[1], d[3]})
	expect("the predecessor of one", 0, ok, none)
	expect("named", 1, ok, ok)
	expect("the predecessor of one", 2, ok, none)
	expect("named, and before CURRENT", 3, ok, ok)
	note.behind()
	expect("while a policy is appended", 1, ok, ok)
	if c := askHolder(t, tr, record.Hash{0xee}, receiver.PartManifest); c != busy {
		t.Errorf("unknown while a policy is appended: %d", c)
	}
	note.note(generation-1, nil) // late
	note.note(generation, nil)
	tr.shelf.held = nil
	expect("the request is over", 1, none, none)
	note.note(generation+1, []record.Hash{d[1]})
	expect("of another install", 1, busy, busy)
}

// Two replicas fetch two checkpoints while a third party asks for the current one and for what is
// not here: each manifest is read once, and an unknown name costs one look at CURRENT.
func TestTheShelfKeepsWhatRequestsName(t *testing.T) {
	t.Parallel()
	tr, o, d := requestedNet(t)
	_, _, generation, _ := tr.catchUp.repl.installedAt()
	tr.catchUp.follow.requested.note(generation, []record.Hash{d[1], d[3]})
	unknown := func(i byte) {
		t.Helper()
		if c := askHolder(t, tr, record.Hash{0xee, i}, receiver.PartManifest); c != receiver.StageNotHeld {
			t.Fatalf("unknown: %d", c)
		}
	}
	unknown(0)
	if n := len(tr.shelf.held); n != 2 {
		t.Fatalf("%d checkpoints", n)
	}
	kept := slices.Clone(tr.shelf.held)
	askHolder(t, tr, d[4], receiver.PartManifest)
	o.take()
	for i := range byte(8) {
		for _, n := range []int{1, 3, 4} {
			if c := askHolder(t, tr, d[n], receiver.PartManifest); c != receiver.StageOK {
				t.Fatalf("checkpoint %d: %d", n, c)
			}
		}
		if names := o.take(); len(names) != 0 {
			t.Fatalf("read again: %q", names)
		}
		unknown(i)
		if names := o.take(); len(names) > 3 || len(names) == 0 {
			t.Fatalf("an unknown name costs %q", names)
		}
	}
	if len(tr.shelf.held) != 3 || !slices.Contains(tr.shelf.held, kept[0]) || !slices.Contains(tr.shelf.held, kept[1]) {
		t.Fatalf("%d checkpoints", len(tr.shelf.held))
	}
}

// A file that is gone is not held, and that is reported.
func TestARequestedCheckpointIsGone(t *testing.T) {
	t.Parallel()
	tr, o, d := requestedNet(t)
	a, _, generation, _ := tr.catchUp.repl.installedAt()
	var told []string
	tr.report = func(op string, _ record.UUID, err error) {
		if err != nil {
			told = append(told, op)
		}
	}
	tr.catchUp.follow.requested.note(generation, []record.Hash{d[1]})
	if err := o.Unlink(t.Context(), storeFile(a, "manifest", d[1])); err != nil {
		t.Fatal(err)
	}
	if c := askHolder(t, tr, d[1], receiver.PartManifest); c != receiver.StageNotHeld || !slices.Contains(told, "requested checkpoint") {
		t.Fatalf("code %d, %q", c, told)
	}
}

// A publishes two checkpoints between the request and the first question of the replica, and
// starts again. The request still ends with the checkpoint that it names.
func TestARequestOutlivesItsPlaceAsCurrent(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6300)
	got := w.asked() // no session yet
	w.publish(1)
	w.restart(roleA)
	w.until("the checkpoint of the request", func() bool { return w.installed(0) && len(w.chain()) == 2 })
	if got.Checkpoint != w.d[0] {
		t.Fatalf("%+v", got)
	}
}

// The producer publishes between two looks of the request at CURRENT: once, and without end.
func TestARequestBesideABusyProducer(t *testing.T) {
	t.Parallel()
	o := &opens{}
	w := newResyncWorldWith(t, 6310, func(m int, rc *RoleConfig) {
		if m == roleA {
			j := rc.Journals.(*SharedJournals)
			o.Backend, j.backend = j.backend, o
		}
	})
	seen, now := 0, 0
	moves := func(times int) {
		o.mu.Lock()
		defer o.mu.Unlock()
		seen = 0
		o.hook = func(name string) {
			if name != "CURRENT" {
				return
			}
			if seen++; seen > 1 && seen <= times+1 {
				now = 1 - now
				w.publish(now)
			}
		}
	}
	moves(1 << 20)
	if got, err := w.request(); !errors.Is(err, fsapi.Unavailable) || !errors.Is(err, errCurrentMoved) || len(w.chain()) != 0 {
		t.Fatalf("%+v, %v", got, err)
	}
	if seen < requestTries || seen > 4*requestTries {
		t.Fatalf("%d looks at CURRENT", seen)
	}
	moves(1)
	if got := w.asked(); got.Checkpoint != w.d[now] || got.Already || seen != 4 {
		t.Fatalf("%+v", got)
	}
}

// A replica that cannot ask A yet does not wait as after a fault, and reads nothing for the try.
func TestAReplicaWithoutASessionTriesAgainSoon(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6320).opened()
	svc := w.svc[roleB]
	svc.follow.pause = time.Hour
	a, _, _, _ := svc.repl.installedAt()
	if err := svc.reachHolder(t.Context(), a); err != nil || svc.follow.away.Load() {
		t.Fatal(err)
	}
	a.Sequencer.Incarnation[0] ^= 1 // no session with that one
	err := svc.reachHolder(t.Context(), a)
	if !errors.Is(err, receiver.ErrNoHolder) || !svc.follow.away.Load() || svc.follow.wait(true) != awayRecheck {
		t.Fatal(err)
	}
	h := &bulkHolder{c: svc, peer: w.w.nodes[roleA].launch}
	if got, err := h.Fetch(t.Context(), receiver.StageRequest{Checkpoint: record.Hash{0xee}, Part: receiver.PartManifest, Count: 1}); err != nil || got[0].Code != receiver.StageNotHeld || svc.follow.away.Load() {
		t.Fatalf("an answer counts as none: %+v %v", got, err)
	}
	if _, err := (&bulkHolder{c: svc, peer: a.Sequencer}).Fetch(t.Context(), receiver.StageRequest{Count: 1}); err == nil || !svc.follow.away.Load() {
		t.Fatal(err)
	}
}
