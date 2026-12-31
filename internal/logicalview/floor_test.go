package logicalview_test

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// Task 9d5, slice 6c6: the receipt floor of a view.

// retire marks cut as durable and takes these claims out.
func (f *viewFixture) retire(t *testing.T, cut record.SelectedRef, ids ...byte) {
	t.Helper()
	for _, durable := range []bool{false, true} {
		if err := f.view.MarkBacking(t.Context(), cut, durable, []byte("replacement")); err != nil {
			t.Fatal(err)
		}
	}
	var claims []fsapi.UUID
	for _, id := range ids {
		claims = append(claims, uid(id))
	}
	if err := f.view.Retire(t.Context(), cut, claims, []byte("replacement")); err != nil {
		t.Fatal(err)
	}
}

// image is the visible one, with its receipt floor and number of receipts.
func (f *viewFixture) image(t *testing.T) storage.Image {
	t.Helper()
	o, err := f.view.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	image, err := o.Image(t.Context(), f.file.Home)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	return image
}

func (f *viewFixture) floor(t *testing.T, what string, floor uint64, receipts int) {
	t.Helper()
	if image := f.image(t); image.ReceiptFloor != floor || len(image.Receipts) != receipts {
		t.Fatalf("%s: a floor of %d and %d receipts, want %d and %d", what, image.ReceiptFloor, len(image.Receipts), floor, receipts)
	}
}

// The floor moves between a plan and its Stage, and the plan still holds. The versions that
// exist stay as they are, also the one at the cut; the next candidate has the floor. An old
// ID is refused although no image knows it.
func TestReceiptFloorSameForPlanAndStage(t *testing.T) {
	f := newLedgerFixture(t, 32)
	f.publish(t, 50, "one")
	f.publish(t, 51, "two")
	cut := f.publish(t, 52, "three")
	planned := f.stage(t, 53, []byte("four"))
	f.retire(t, cut, 50, 51, 52)
	f.floor(t, "after the retirement", 0, 3)
	e := f.selectStage(t, planned)
	if err := f.view.Publish(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	f.floor(t, "the next version", 3, 1)
	if got := readFile(t, f.view, f.file); got != "foure" { // over "three"
		t.Fatalf("%q", got)
	}
	f.publish(t, 54, "five")
	f.floor(t, "the one after it", 3, 2)
	for _, id := range []byte{50, 53} {
		_, err := f.view.Stage(t.Context(), f.stage(t, id, []byte("again")))
		requireError(t, err, fsapi.Stale)
	}
}

// Without a permanent ledger nothing moves, and neither while a claim up to the cut is left:
// its receipt would be gone while nobody proved that it may go.
func TestReceiptFloorNeedsAWholeRetirement(t *testing.T) {
	f := newViewFixture(t)
	f.publish(t, 50, "one")
	f.retire(t, f.publish(t, 51, "two"), 50, 51)
	f.publish(t, 52, "three")
	f.floor(t, "without a ledger", 0, 3)

	f = newLedgerFixture(t, 32)
	f.publish(t, 50, "one")
	cut := f.publish(t, 51, "two")
	f.retire(t, cut, 51)
	f.publish(t, 52, "three")
	f.floor(t, "with a claim left", 0, 3)
	f.retire(t, cut, 50) // the view still has the version: a pass that comes again
	f.publish(t, 53, "four")
	f.floor(t, "with none left", 2, 2)
}

// Files that a candidate does not change stay as they are, with their receipts.
func TestReceiptFloorOnlyWithAChange(t *testing.T) {
	c, _, file := viewConfig(t)
	c.Limits.Ledger = 32
	other := c.Baseline[0]
	volume := uid(9)
	root := fsapi.ObjectID{Home: volume, Allocation: uid(2)}
	other.Data, other.Image.Volume, other.Image.Root, other.Image.Entries, other.Image.Payloads = nil, volume, root, nil, nil
	top := other.Image.Objects[0]
	top.Descriptor.Object, top.Attr.Object, top.Parent = root, root, &storage.Parent{Object: root, Revision: 1}
	other.Image.Objects = []storage.Object{top}
	other.Image.Position.Volume, other.Image.Position.Sequence = volume, 1
	other.Image.Receipts = []storage.Receipt{{Sequence: 1, ID: uid(49)}}
	c.Baseline = append(c.Baseline, other)
	v := c.Authority.Volumes[0]
	v.Volume = volume
	c.Authority.Volumes = append(c.Authority.Volumes, v)
	view, err := logicalview.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	f := &viewFixture{config: c, view: view, file: file}
	f.retire(t, f.publish(t, 50, "one"), 50)
	f.publish(t, 51, "two")
	f.floor(t, "the changed one", 1, 1)
	f.file.Home = volume
	f.floor(t, "the other one", 0, 1)
}

// What the receipts took is room for files again.
func TestReceiptFloorMakesRoom(t *testing.T) {
	c, root, file := viewConfig(t)
	c.Limits.Ledger, c.Limits.MaxSnapshotBytes = 64, 8<<10
	view, err := logicalview.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	f := &viewFixture{config: c, view: view, root: root, file: file}
	var cut record.SelectedRef
	for id := range byte(6) {
		cut = f.publish(t, 50+id, "x")
	}
	image := f.image(t)
	raw, err := storage.EncodeImage(image, storage.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	large := make([]byte, 8<<10-len(raw)) // fits without one of the receipts
	_, err = f.view.Stage(t.Context(), f.stage(t, 60, large))
	requireError(t, err, fsapi.NoSpace)
	f.retire(t, cut, 50, 51, 52, 53, 54, 55)
	f.publish(t, 60, string(large))
	f.floor(t, "after it", 6, 1)
}

// A candidate that was staged over the floor is replayed with its own when the view is
// restored, and a state whose floor nothing vouches for is refused.
func TestReceiptFloorOfARestoredView(t *testing.T) {
	f := newLedgerFixture(t, 32)
	f.publish(t, 50, "one")
	cut := f.publish(t, 51, "two")
	f.retire(t, cut, 50, 51)
	g := f.stage(t, 52, []byte("open"))
	digest, err := f.view.Stage(t.Context(), g)
	if err != nil {
		t.Fatal(err)
	}
	without := func(s *logicalview.RecoveryState) {
		s.Identities = slices.DeleteFunc(s.Identities, func(id logicalview.RecoveryIdentity) bool { return id.ID == uid(50) })
	}
	_, err = f.restoring(t, without) // only the candidate has the floor
	requireError(t, err, fsapi.Stale)
	if f.view, err = f.restoring(t, nil); err != nil {
		t.Fatal(err)
	}
	e := evidence(g, digest)
	if err := f.view.Select(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	e.Acks = slices.Clone(f.config.Domains)
	if err := f.view.Publish(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	f.floor(t, "the candidate", 2, 1)
	if _, err := f.restoring(t, nil); err != nil {
		t.Fatal(err)
	}
	_, err = f.restoring(t, without)
	requireError(t, err, fsapi.Stale)

	raw := recoveryBytes(t, f.view)
	f.config.Limits.Ledger = 0
	_, err = logicalview.Restore(t.Context(), f.config, bytes.NewReader(raw), []byte("recovery"))
	requireError(t, err, fsapi.Stale)
	f.config.Limits.Ledger = 32
	f.config.Baseline = slices.Clone(f.config.Baseline)
	f.config.Baseline[0].Image = f.image(t)
	f.config.Baseline[0].Data = [][]byte{[]byte("opene")} // whatever the files are
	if _, err = logicalview.New(t.Context(), f.config); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("a new view on it: %v", err)
	}
}

// Only a view without claims and with an ID for each of them forgets receipts on request.
func TestForgetReceipts(t *testing.T) {
	f := newLedgerFixture(t, 32)
	f.publish(t, 50, "one")
	cut := f.publish(t, 51, "two")
	f.retire(t, cut, 50)
	requireError(t, f.view.ForgetReceipts(f.file.Home, 1), fsapi.Stale) // a claim is there
	f.retire(t, cut, 51)
	less, err := f.restoring(t, func(s *logicalview.RecoveryState) {
		s.Identities = slices.DeleteFunc(s.Identities, func(id logicalview.RecoveryIdentity) bool { return id.ID == uid(50) })
	})
	if err != nil {
		t.Fatal(err)
	}
	requireError(t, less.ForgetReceipts(f.file.Home, 2), fsapi.Stale) // one ID for two receipts
	if err := less.ForgetReceipts(f.file.Home, 1); err != nil {
		t.Fatal(err)
	}
	more, err := f.restoring(t, func(s *logicalview.RecoveryState) {
		s.Identities = append(s.Identities, logicalview.RecoveryIdentity{ID: uid(60), State: 3})
	})
	if err != nil {
		t.Fatal(err)
	}
	requireError(t, more.ForgetReceipts(f.file.Home, 3), fsapi.Stale) // the files are at 2
	requireError(t, f.view.ForgetReceipts(uid(99), 1), fsapi.Stale)
	if err := f.view.ForgetReceipts(f.file.Home, 2); err != nil {
		t.Fatal(err)
	}
	off := newViewFixture(t)
	requireError(t, off.view.ForgetReceipts(off.file.Home, 0), fsapi.Stale)
}

// A retired version is gone with all its images: nothing behind the list still holds it.
func TestRetireLetsTheVersionsGo(t *testing.T) {
	f := newLedgerFixture(t, 16)
	var cut record.SelectedRef
	for id := byte(50); id < 55; id++ {
		cut = f.publish(t, id, "write")
	}
	if listed, _ := f.view.VersionsHeld(); listed < 5 {
		t.Fatalf("%d versions before", listed)
	}
	f.retire(t, cut, 50, 51, 52, 53, 54)
	if listed, behind := f.view.VersionsHeld(); listed != 1 || behind != 0 {
		t.Fatalf("%d versions in the list and %d behind it", listed, behind)
	}
}

// A new view over files whose receipts are gone needs the operations of before them, and refuses each of these.
func TestANewViewOverAReceiptFloor(t *testing.T) {
	f := newLedgerFixture(t, 32)
	f.publish(t, 50, "one")
	f.publish(t, 51, "two")
	image := f.image(t)
	var err error
	c, _, _ := viewConfig(t) // with a budget of its own
	files := storage.Snapshot{Data: [][]byte{[]byte(readFile(t, f.view, f.file))}}
	if files.Image, err = storage.RaiseReceiptFloor(image, image.Position.Sequence); err != nil {
		t.Fatal(err)
	}
	c.Baseline = []storage.Snapshot{files}
	for what, x := range map[string]struct {
		ledger int
		used   []fsapi.UUID
		want   error
	}{
		"no operations":      {32, nil, fsapi.Unsupported},
		"one too few":        {32, []fsapi.UUID{uid(50)}, fsapi.Unsupported},
		"another order":      {32, []fsapi.UUID{uid(51), uid(50)}, fsapi.Invalid},
		"one twice":          {32, []fsapi.UUID{uid(50), uid(50)}, fsapi.Invalid},
		"no ledger":          {0, []fsapi.UUID{uid(50), uid(51)}, fsapi.Unsupported},
		"a ledger too small": {1, []fsapi.UUID{uid(50), uid(51)}, fsapi.NoSpace},
	} {
		c.Limits.Ledger, c.Used = x.ledger, x.used
		if _, err := logicalview.New(t.Context(), c); !errors.Is(err, x.want) {
			t.Errorf("%s: %v", what, err)
		}
	}
	c.Limits.Ledger, c.Used = 32, []fsapi.UUID{uid(50), uid(51)}
	if err := logicalview.CheckBaseline(c.Limits, c.Baseline, c.Used); err != nil {
		t.Fatal(err)
	}
	if f.view, err = logicalview.New(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	for _, id := range []byte{50, 51} {
		_, err := f.view.Stage(t.Context(), f.stage(t, id, []byte("again")))
		requireError(t, err, fsapi.Stale)
	}
	f.publish(t, 52, "three")
	f.floor(t, "the first change", 2, 1)
}

// The receipts can take the bytes that the files leave long before half of the claims are taken. A retirement gives them back.
func TestHalfFullOfReceipts(t *testing.T) {
	c, root, file := viewConfig(t)
	c.Limits.Ledger, c.Limits.Claims, c.Limits.Versions = 64, 64, 64
	view, err := logicalview.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	empty, _ := view.UsedBytes()
	if err := view.Close(); err != nil {
		t.Fatal(err)
	}
	c.Limits.MaxSnapshotBytes = int64(empty) + 1200 //nolint:gosec // small; room for about seven receipts
	if view, err = logicalview.New(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	f := &viewFixture{config: c, view: view, root: root, file: file}
	var ids []byte
	var cut record.SelectedRef
	for id := byte(50); !view.HalfFull(); id++ {
		if len(ids) > 5 {
			t.Fatalf("%d changes, and the view does not say that it fills", len(ids))
		}
		ids, cut = append(ids, id), f.publish(t, id, "x")
	}
	if len(ids) < 3 {
		t.Fatalf("half full behind %d changes", len(ids))
	}
	f.retire(t, cut, ids...)
	if view.HalfFull() {
		t.Fatal("the receipts below the retirement count still")
	}
	f.publish(t, 60, "y")
	if view.HalfFull() {
		t.Fatal("one change behind the retirement")
	}
}

// A change that would fit without the receipts of earlier ones is refused by another name than one that never fits, and a start is due from then on,
// also far below half of the bytes. A transaction is told the same before it begins. Behind the retirement both go.
func TestRoomThatOnlyReceiptsTake(t *testing.T) {
	c, root, file := viewConfig(t)
	c.Limits.Ledger, c.Limits.Claims, c.Limits.Versions = 64, 64, 64
	view, err := logicalview.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	empty, _ := view.UsedBytes()
	if err := view.Close(); err != nil {
		t.Fatal(err)
	}
	c.Limits.MaxSnapshotBytes = int64(empty) + 1200 //nolint:gosec // small
	if view, err = logicalview.New(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	f := &viewFixture{config: c, view: view, root: root, file: file}
	f.publish(t, 50, "x")
	cut := f.publish(t, 51, "x")
	if err := view.RoomForTransaction(); err != nil || view.HalfFull() {
		t.Fatalf("two changes, and there is no room: %v", err)
	}
	const only = 900 // too much beside two receipts and its own
	s := f.stage(t, 90, bytes.Repeat([]byte("y"), only))
	if _, err := view.Stage(t.Context(), f.stage(t, 90, bytes.Repeat([]byte("y"), 1300))); !errors.Is(err, fsapi.NoSpace) || errors.Is(err, logicalview.ErrReceipts) || view.HalfFull() {
		t.Fatalf("a change that never fits: %v, half full %v", err, view.HalfFull())
	}
	if _, err := view.Stage(t.Context(), s); !errors.Is(err, logicalview.ErrReceipts) || !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("a change that only the receipts keep out: %v", err)
	}
	if !view.HalfFull() {
		t.Fatal("no start is due")
	}
	f.retire(t, cut, 50, 51)
	if view.HalfFull() {
		t.Fatal("a start is due behind the retirement")
	}
	if err := view.Publish(t.Context(), f.selectStage(t, s)); err != nil { // the change goes behind the retirement
		t.Fatal(err)
	}

	// Now little is left, and most of what is taken are the data. A transaction still waits for the receipts.
	f.publish(t, 91, "x")
	used, _ := view.UsedBytes()
	wants := c.Limits.MaxSnapshotBytes / 8
	if free := c.Limits.MaxSnapshotBytes - int64(used); free > wants { //nolint:gosec // small
		t.Fatalf("%d bytes are free, and a transaction wants %d", free, wants)
	}
	if err := view.RoomForTransaction(); !errors.Is(err, logicalview.ErrReceipts) || !view.HalfFull() {
		t.Fatalf("a transaction beside the receipts, %d of %d bytes used, half full %v: %v", used, c.Limits.MaxSnapshotBytes, view.HalfFull(), err)
	}
	f.retire(t, *view.Frontiers().Visible, 90, 91)
	f.publish(t, 92, "x") // another client writes on, so there is a receipt again: it waits for one retirement only
	if err := view.RoomForTransaction(); err != nil {
		t.Fatalf("a transaction behind the retirement, %d of %d bytes used: %v", used, c.Limits.MaxSnapshotBytes, err)
	}
	r := prepared(t, f, 93)
	r.Discard()
	if err := r.Release(); err != nil {
		t.Fatal(err)
	}
	if err := view.RoomForTransaction(); !errors.Is(err, logicalview.ErrReceipts) {
		t.Fatalf("the next transaction: %v", err)
	}
}
