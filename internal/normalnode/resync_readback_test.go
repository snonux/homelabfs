package normalnode

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// How often B reads the installed checkpoint back, and how an install that was cut short goes on.

// hookDisk asks before each Open for reading, Rename and Mkdir, and lists the installed
// artifacts that were opened.
type hookDisk struct {
	*gcDisk
	open, rename, mkdir func(name string) error // or nil
	artifacts           []string
}

func askHook(f func(string) error, name string) error {
	if f == nil {
		return nil
	}
	return f(name)
}

func (d *hookDisk) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	if flags == os.O_RDONLY {
		if strings.HasPrefix(path.Base(path.Dir(name)), "root-") {
			d.artifacts = append(d.artifacts, path.Base(name))
		}
		if err := askHook(d.open, name); err != nil {
			return nil, err
		}
	}
	return d.gcDisk.Open(ctx, name, flags, mode)
}

func (d *hookDisk) Rename(ctx context.Context, from, to string) error {
	if err := askHook(d.rename, to); err != nil {
		return err
	}
	return d.gcDisk.Rename(ctx, from, to)
}

func (d *hookDisk) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	if err := askHook(d.mkdir, name); err != nil {
		return err
	}
	return d.gcDisk.Mkdir(ctx, name, mode)
}

// readbackWorld is a B before its first resync, whose steps, pin and receiver share one disk
// and one memory of its readbacks, as in a daemon.
type readbackWorld struct {
	*coveredWorld
	t         *testing.T
	b         *Replication
	c         *CatchUp
	d         *hookDisk
	stream    record.OriginStream // A's
	through   uint64
	permitted func() bool
}

func newReadbackWorld(t *testing.T, seed uint64) *readbackWorld {
	t.Helper()
	cw, b, own, stream, through := review4m5PinWorld(t, seed)
	if err := writePoliciesOnA(t, cw); err != nil {
		t.Fatal(err)
	}
	w := &readbackWorld{coveredWorld: cw, t: t, b: b, c: readyB(t, cw, b, own), d: &hookDisk{gcDisk: own}, stream: stream, through: through}
	w.c.journals = NewSharedJournals(w.d, trimLimits)
	b.roles.cfg.Journals = w.c.journals
	_, hash, _, _ := b.installedAt()
	b.roles.cfg.runs.capacity = replicaCapacity{authority: hash, digest: record.Hash{1}}
	h, _, err := storeHolder(t.Context(), cw.disk, cw.authority)
	if err != nil || h == nil {
		t.Fatal(h, err)
	}
	w.c.holders = []receiver.StageSource{h}
	w.c.o.Report = func(string, record.UUID, error) {}
	w.reopens()
	return w
}

// reopens gives B another round over its disk, as a restart does.
func (w *readbackWorld) reopens() {
	w.t.Helper()
	ctx, stream := w.t.Context(), originStream(w.authority, w.b.local.Node, w.b.roles.cfg.Journal)
	src, err := segment.OpenRollingOriginSource(ctx, w.d, stream, trimLimits)
	if err != nil {
		w.t.Fatal(err)
	}
	rcv, err := receiver.Open(ctx, receiver.Config{Backend: w.d, Self: w.b.local, Authority: w.authority, Volume: w.authority.Volumes[0].Volume,
		Own: src, OwnStream: stream, OwnLimits: trimLimits, CopyLimits: trimLimits, Readback: &w.c.journals.installed,
		Permitted: func() bool { return w.permitted == nil || w.permitted() }})
	if err != nil {
		w.t.Fatal(err)
	}
	w.c.round = &catchUpRound{receiver: rcv, generation: 1, volume: w.authority.Volumes[0]}
}

func (w *readbackWorld) drive() error { return driveReplicaResync(w.t.Context(), w.c) }

func (w *readbackWorld) mustDrive() {
	w.t.Helper()
	if err := w.drive(); err != nil {
		w.t.Fatal(err)
	}
}

// opened are the installed artifacts that do opened.
func (w *readbackWorld) opened(do func()) []string {
	w.d.artifacts = nil
	do()
	return slices.Clone(w.d.artifacts)
}

// installed wants the copies of the other nodes' journals open at the installed cuts.
func (w *readbackWorld) installed() {
	w.t.Helper()
	cuts, err := closureCuts(w.t.Context(), w.d, w.authority)
	if err != nil || len(cuts) == 0 {
		w.t.Fatal("nothing is installed", err)
	}
	for _, cut := range cuts {
		if cut.Stream.Origin == w.b.local.Node || cut.Through == 0 {
			continue
		}
		if _, err := w.c.round.receiver.Copy(cut.Stream); err != nil {
			w.t.Fatal(err)
		}
		if st := w.c.round.receiver.Status(cut.Stream); st.Through < cut.Through {
			w.t.Fatalf("the copy of %s is at %d, not at %d", cut.Stream.Origin, st.Through, cut.Through)
		}
	}
}

func (w *readbackWorld) freed() {
	w.t.Helper()
	pins, err := w.b.partnerPinsWithin(w.t.Context(), w.stream, w.through, receiver.InstalledRecheck) // as notePin does
	if err != nil || len(pins) != 0 {
		w.t.Fatal(pins, err)
	}
}

// The first credit of the pin needs a whole readback, and one that fails gives none. Then
// neither the steps nor the pin read an artifact before InstalledRecheck, and the driver, which
// runs beside the steps, reads first.
func TestThePinAndTheDriverShareAReadback(t *testing.T) {
	w := newReadbackWorld(t, 7861)
	copyJournalsTo(t, w.coveredWorld, w.c.round.receiver)
	bad := true
	w.d.open = func(name string) error {
		if bad && strings.HasPrefix(path.Base(path.Dir(name)), "root-") {
			return errInjected
		}
		return nil
	}
	for range 3 {
		if err := w.drive(); !errors.Is(err, errInjected) {
			t.Fatal("an install without its readback:", err)
		}
		if pins, err := w.b.partnerPins(t.Context(), w.stream, w.through); !errors.Is(err, errInjected) {
			t.Fatal("a credit before the first whole readback:", pins, err)
		}
	}
	bad = false
	if got := w.opened(w.mustDrive); len(got) == 0 {
		t.Fatal("the install ended without a readback")
	}
	w.installed()
	var ahead time.Duration
	w.c.journals.installed.Now = func() time.Time { return time.Now().Add(ahead) }
	quiet := func() {
		t.Helper()
		if got := w.opened(func() { w.freed(); w.mustDrive(); w.freed() }); len(got) != 0 {
			t.Fatalf("read %v again", got)
		}
	}
	quiet()
	ahead += receiver.InstalledRecheck * 6 / 10
	if got := w.opened(w.freed); len(got) != 0 {
		t.Fatalf("the pin read %v after %s", got, ahead)
	}
	if got := w.opened(w.mustDrive); len(got) == 0 {
		t.Fatalf("the driver read nothing after %s", ahead)
	}
	ahead += receiver.InstalledRecheck * 6 / 10
	if got := w.opened(w.freed); len(got) != 0 {
		t.Fatalf("the pin did not count the driver's readback: %v", got)
	}
	bad = true // the driver is due, the pin not yet
	if err := w.drive(); !errors.Is(err, errInjected) {
		t.Fatal("the driver did not see the damage:", err)
	}
	if pins, err := w.b.partnerPinsWithin(t.Context(), w.stream, w.through, receiver.InstalledRecheck); !errors.Is(err, errInjected) {
		t.Fatal("the pin credits the damage that the driver saw:", pins, err)
	}
	bad = false
	if got := w.opened(w.freed); len(got) == 0 {
		t.Fatal("a mended file counts without a readback")
	}
	ahead += receiver.InstalledRecheck
	if got := w.opened(w.freed); len(got) == 0 {
		t.Fatal("the pin counts a readback for too long")
	}
	quiet()
	if got := w.opened(func() { _, _ = pinWhy(t, w.b, w.stream, w.through) }); len(got) == 0 {
		t.Fatal("a trim rests on a readback of before")
	}
	if got := w.opened(w.reopens); len(got) == 0 {
		t.Fatal("a new round read nothing")
	}
}

// An install stops when it has changed a copy and before ROOT is there. It opens A's copy again. If
// that fails too, the driver does. It finds the policy in it and goes on: in the same round, and
// after a restart. Until then the changed copy, C's, takes no frame and has no checkpoint.
func TestTheDriverFinishesAnInstallThatHasNoRoot(t *testing.T) {
	for name, c := range map[string]struct{ restart, closed bool }{
		"the same round":                {},
		"a restart":                     {restart: true},
		"the same round, a closed copy": {closed: true},
		"a restart, a closed copy":      {restart: true, closed: true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newReadbackWorld(t, 7862)
			w.copyOfA() // C's copy is behind, so the install changes it
			for range 2 {
				if err := w.withoutRoot(c.closed); !errors.Is(err, errInjected) {
					t.Fatal("not stopped at ROOT:", err)
				}
				if _, err := w.c.round.receiver.Copy(w.stream); (err != nil) != c.closed {
					t.Fatalf("A's copy: %v, want closed %v", err, c.closed)
				}
			}
			w.takesNoFrameOfC()
			if c.restart {
				w.reopens()
				w.takesNoFrameOfC()
			}
			w.mustDrive()
			w.installed()
			w.freed()
		})
	}
}

// withoutRoot drives an install that cannot write ROOT, and with closed cannot open a copy
// from then on.
func (w *readbackWorld) withoutRoot(closed bool) error {
	stopped := false
	w.d.rename = func(to string) error {
		if path.Base(to) == "ROOT" {
			stopped = true
			return errInjected
		}
		return nil
	}
	w.d.open = func(name string) error {
		if stopped && closed && strings.HasPrefix(name, "replica-v3/") {
			return errInjected
		}
		return nil
	}
	defer func() { w.d.rename, w.d.open = nil, nil }()
	return w.drive()
}

// takesNoFrameOfC: the copy of C's journal waits for ROOT.
func (w *readbackWorld) takesNoFrameOfC() {
	w.t.Helper()
	n := w.nodes[roleC]
	stream := originStream(w.authority, n.launch.Node, n.r.roles.cfg.Journal)
	src, err := segment.OpenOriginSource(w.t.Context(), w.disks[roleC], stream, segment.Limits{})
	if err != nil {
		w.t.Fatal(err)
	}
	cur, err := src.Cursor(w.t.Context(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	frame, _, err := cur.Next(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	rcv := w.c.round.receiver
	if _, err := rcv.Ingest(w.t.Context(), n.launch.Node, frame); !errors.Is(err, receiver.ErrResyncPending) {
		w.t.Fatal("C's copy takes a frame before ROOT is there:", err)
	}
	kept, err := rcv.Checkpoints()
	if err != nil || slices.ContainsFunc(kept, func(k receiver.Checkpoint) bool { return k.Stream == stream }) {
		w.t.Fatal("C's copy has a checkpoint before ROOT is there:", kept, err)
	}
}

// A copy of A's journal that does not open is no copy without a policy.
func TestAClosedCopyOfAsJournalIsReported(t *testing.T) {
	w := newReadbackWorld(t, 7863)
	w.mustDrive() // no copy at all: nothing to do
	copyJournalsTo(t, w.coveredWorld, w.c.round.receiver)
	dir := strings.Replace(segment.OriginDirectory(w.stream), "origin-v3", "replica-v3", 1)
	flipByte(t, w.d.gcDisk, dir+"/s00000000000000000001.hfsn")
	w.reopens()
	if err := w.drive(); !errors.Is(err, receiver.ErrCopyUnusable) {
		t.Fatal("a damaged copy of A's journal:", err)
	}
}

// A promise closes the authority during the transfer. The install changes no copy and says so;
// a run reports no failure. With the permission back it goes on.
func TestNoInstallWithoutPermission(t *testing.T) {
	w := newReadbackWorld(t, 7864)
	copyJournalsTo(t, w.coveredWorld, w.c.round.receiver)
	yes := false
	w.permitted = func() bool { return yes }
	var reports []error
	w.c.o.Report = func(_ string, _ record.UUID, err error) { reports = append(reports, err) }
	if err := w.drive(); !errors.Is(err, receiver.ErrNotPermitted) {
		t.Fatal("installed without permission:", err)
	}
	w.c.reviewRun(t.Context(), w.authority)
	if len(reports) != 0 {
		t.Fatalf("reported %v", reports)
	}
	if cuts, err := closureCuts(t.Context(), w.d, w.authority); err != nil || len(cuts) != 0 {
		t.Fatalf("a ROOT without permission: %v, %v", cuts, err)
	}
	if _, err := w.c.round.receiver.Copy(w.stream); err != nil {
		t.Fatal("A's copy was changed:", err)
	}
	yes = true
	w.mustDrive()
	w.installed()
}

// The run ends while the install opens a copy that it did not have open. No copy is changed, and
// the open that was cut does not count as a failure of that copy: the next run installs.
func TestACancelWhileTheInstallOpensACopy(t *testing.T) {
	w := newReadbackWorld(t, 7865)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	seen := 0
	w.copyOfA() // only A's journal, so the install has to make C's copy
	w.d.mkdir = func(name string) error {
		if strings.HasPrefix(name, "replica-v3/") {
			seen++
			cancel()
		}
		return ctx.Err()
	}
	if err := driveReplicaResync(ctx, w.c); !errors.Is(err, context.Canceled) || seen == 0 {
		t.Fatal(err, seen)
	}
	w.d.mkdir = nil
	if cuts, err := closureCuts(t.Context(), w.d, w.authority); err != nil || len(cuts) != 0 {
		t.Fatalf("a ROOT after the cancel: %v, %v", cuts, err)
	}
	if _, err := w.c.round.receiver.Copy(w.stream); err != nil {
		t.Fatal("A's copy was changed:", err)
	}
	w.mustDrive()
	w.installed()
}

// copyOfA gives B A's journal alone.
func (w *readbackWorld) copyOfA() {
	w.t.Helper()
	ctx := w.t.Context()
	src, err := segment.OpenOriginSource(ctx, w.disks[roleA], w.stream, segment.Limits{})
	if err != nil {
		w.t.Fatal(err)
	}
	cur, err := src.Cursor(ctx, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	for {
		raw, _, err := cur.Next(ctx)
		if errors.Is(err, io.EOF) {
			return
		}
		if err == nil {
			_, err = w.c.round.receiver.Ingest(ctx, w.stream.Origin, raw)
		}
		if err != nil {
			w.t.Fatal(err)
		}
	}
}
