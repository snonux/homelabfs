package normalnode

// Attacks of the independent review of hb5 part 6a: the view of a replica from
// its installed checkpoint, and that of A from its own. A red test shows a fault.

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// A drops all but its newest manifests. It still begins at the newest one, and at
// the empty volume for each slot below that.
func TestReviewHb5N6aAAfterManyCheckpoints(t *testing.T) {
	w := newStartWorld(t, 7801)
	var at closurestore.Checkpoint
	for range 5 {
		w.slots(roleC, roleB)
		at = w.published()
	}
	last := w.slots(roleC)
	w.fed(roleA)
	for slot := uint64(1); slot <= last; slot++ {
		if slot < at.Manifest.Cut.Slot.Serial {
			w.begun(roleA, slot, nil)
		} else {
			w.begun(roleA, slot, &at)
		}
	}
}

// Another checkpoint is installed between the rebuild and the look at the journals. The
// answer must not be the view of the first with positions that only the second proves.
func TestReviewHb5N6aInstallBehindTheRebuild(t *testing.T) {
	for _, whole := range []bool{false, true} { // B lacks frames of C before the second one, or not
		w := newStartWorld(t, 7802)
		w.slots(roleC, roleB, roleC)
		first := w.published()
		w.resynced(first)
		last := w.slots(roleC)
		w.fed(roleB)
		w.slots(roleC, roleB)
		if whole {
			w.fed(roleB)
		}
		second := w.published()
		order := w.ordered()
		b := w.svc[roleB]
		time.Sleep(2 * time.Millisecond)
		if err := b.current().flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		s, cut, from, err := b.replicaViewFrom(t.Context(), last)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.installs(t.Context(), order); err != nil {
			t.Fatal(err)
		}
		received, durable, err := b.certified(t.Context(), b.current(), cut, from)
		t.Logf("whole %v: received %d, durable %d, base of A's copy %d: %v", whole, received, durable, suffixBase(w.copyAtB(roleA).OriginSource), err)
		if err == nil && (received < cut.Certificate.Sequence || cut.Certificate.Sequence < suffixBase(w.copyAtB(roleA).OriginSource)) {
			t.Error("a certificate that no frame here is")
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		w.unused(roleB)
		w.readOn(second)
		w.fed(roleB)
		w.begun(roleB, second.Manifest.Cut.Slot.Serial, &second)
	}
}

// readOn has B fetch C's journal on from where the checkpoint ends.
func (w *startWorld) readOn(at closurestore.Checkpoint) {
	w.t.Helper()
	for _, sc := range at.Manifest.Sources {
		if c := w.own(roleC); sc.Stream == c.Stream() && suffixBase(w.copyAtB(roleC).OriginSource) > sc.Through {
			cur, err := c.Cursor(w.t.Context(), sc.Last)
			if err != nil {
				w.t.Fatal(err)
			}
			w.read[[2]int{roleB, roleC}] = cur
		}
	}
}

// heldRebuild stops a rebuild of B in the first file of its checkpoint.
func (w *startWorld) heldRebuild(ctx context.Context, slot uint64) (goOn func(), done chan error) {
	reading, open := make(chan struct{}), make(chan struct{})
	var once sync.Once
	w.hook[roleB].checkpoints.set(func(name string) {
		if strings.Contains(name, "/root-") {
			once.Do(func() { close(reading); <-open })
		}
	})
	done = make(chan error, 1)
	go func() {
		s, _, _, err := w.svc[roleB].replicaViewFrom(ctx, slot)
		if s != nil {
			err = errors.Join(err, s.Close())
		}
		done <- err
	}()
	<-reading
	return func() { close(open) }, done
}

func (w *startWorld) soon(what string, f func()) {
	w.t.Helper()
	over := make(chan struct{})
	go func() { defer close(over); f() }()
	select {
	case <-over:
	case <-time.After(5 * time.Second):
		w.t.Fatal(what, "waits for a rebuild")
	}
}

// While a rebuild reads the installed checkpoint, frames come in, B confirms them, A publishes
// and orders, and a whole step of B's catch-up ends.
func TestReviewHb5N6aNothingWaitsForARebuild(t *testing.T) {
	w := newStartWorld(t, 7803)
	w.slots(roleC, roleB, roleC)
	first := w.published()
	w.resynced(first)
	last := w.slots(roleC)
	w.fed(roleB)
	goOn, done := w.heldRebuild(t.Context(), last)
	w.slots(roleC, roleB)
	w.soon("intake", func() { w.fed(roleB) })
	w.soon("a receiver checkpoint", func() {
		if err := w.svc[roleB].current().flush(t.Context()); err != nil {
			t.Error(err)
		}
	})
	w.soon("a checkpoint of A", func() { w.published() })
	w.soon("a step", func() { w.svc[roleB].step(t.Context()) })
	goOn()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	w.unused(roleB)
}

// The end of the round is not held up by a rebuild that waits for a running install, nor by an
// install that waits for a rebuild, and neither leaves anything.
func TestReviewHb5N6aStopWithBothWaiting(t *testing.T) {
	w := newStartWorld(t, 7804)
	w.slots(roleC, roleB, roleC)
	first := w.published()
	w.resynced(first)
	last := w.slots(roleC)
	w.fed(roleB)
	w.slots(roleC)
	w.published()
	order := w.ordered()
	b := w.svc[roleB]
	goOn, done := w.heldRebuild(t.Context(), last)
	r := b.current()
	installed := make(chan error, 1)
	b.runResync(t.Context(), r, func(ctx context.Context) error {
		err := w.installs(ctx, order)
		installed <- err
		return err
	})
	time.Sleep(20 * time.Millisecond)
	ended := make(chan error, 1)
	go func() { ended <- b.end() }()
	select { // the install ends though the rebuild is still in its disk call
	case err := <-installed:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the install does not end")
	}
	goOn()
	if err := <-done; !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	w.unused(roleB)
	w.hook[roleB].checkpoints.set(nil)
	b.journals.installed = receiver.InstalledReadback{}
	w.begins(roleB)
	w.begun(roleB, last, &first)
}

// One inspection after another. An ordered install still gets its turn.
func TestReviewHb5N6aInspectionsDoNotStarveAnInstall(t *testing.T) {
	w := newStartWorld(t, 7805)
	w.slots(roleC, roleB, roleC)
	first := w.published()
	w.resynced(first)
	last := w.slots(roleC)
	w.fed(roleB)
	w.slots(roleC)
	w.published()
	order := w.ordered()
	time.Sleep(2 * time.Millisecond)
	if err := w.svc[roleB].current().flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	stop, asked := make(chan struct{}), 0
	var wg sync.WaitGroup
	var mu sync.Mutex
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				_, _ = w.svc[roleB].InspectReplica(t.Context(), w.volume(), last)
				mu.Lock()
				asked++
				mu.Unlock()
			}
		})
	}
	time.Sleep(50 * time.Millisecond)
	short, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	began := time.Now()
	err := w.installs(short, order)
	took := time.Since(began)
	close(stop)
	wg.Wait()
	t.Logf("the install took %v beside %d inspections: %v", took, asked, err)
	if err != nil {
		t.Fatal(err)
	}
	w.unused(roleB)
}

// A's word names another certificate for the cut of the installed checkpoint. That needs no
// frame, so only the comparison with the manifest can find it.
func TestReviewHb5N6aAnotherCertificateAtTheCut(t *testing.T) {
	w := newStartWorld(t, 7806)
	w.slots(roleC, roleB, roleC)
	first := w.published()
	w.resynced(first)
	b := w.svc[roleB]
	lie := first.Manifest.Cut
	lie.Certificate.SHA256[0] ^= 1
	r, err := b.newViewRun(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if r.from, err = r.startFor(t.Context(), lie.Slot.Serial); err != nil {
		t.Fatal(err)
	}
	h, err := newReplicaHistory(t.Context(), r.wholeCopy, r.round.own, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, cut := range []record.SelectedRef{lie, first.Manifest.Cut} {
		s, err := r.behind(t.Context(), cut, h)
		if (err == nil) != (cut == first.Manifest.Cut) {
			t.Errorf("cut %x: %v", cut.Certificate.SHA256[:4], err)
		}
		if s != nil {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}
		w.unused(roleB)
	}
}

// B confirmed frames of C behind the checkpoint, and then its whole copy of that journal is
// gone when it starts again. "One frame that is gone is an error, also if the slot does not
// need it", so the slot of the cut must have no answer.
func TestReviewHb5N6aALostCopyBehindTheCheckpoint(t *testing.T) {
	w := newStartWorld(t, 7807)
	w.slots(roleC, roleB, roleC)
	first := w.published()
	w.resynced(first)
	w.slots(roleC)
	w.fed(roleB)
	w.begun(roleB, 3, &first)
	c := w.own(roleC).Stream()
	file := w.copyFile(roleB, roleC, first.Manifest.Sources[0].Through+1)
	for _, sc := range first.Manifest.Sources {
		if sc.Stream == c {
			file = w.copyFile(roleB, roleC, sc.Through+1)
		}
	}
	dir := file[:strings.LastIndex(file, "/")]
	if err := w.svc[roleB].end(); err != nil {
		t.Fatal(err)
	}
	if err := w.hook[roleB].Simulator.Rename(t.Context(), dir, dir+"-gone"); err != nil {
		t.Fatal(err)
	}
	w.svc[roleB].journals.installed = receiver.InstalledReadback{}
	a, _, generation, _ := w.nodes[roleB].r.installedAt()
	if err := w.svc[roleB].begin(t.Context(), a, generation); err != nil {
		t.Log("B does not begin:", err)
		return
	}
	time.Sleep(2 * time.Millisecond)
	if err := w.svc[roleB].current().flush(t.Context()); err != nil {
		t.Log("flush:", err)
	}
	got, err := w.svc[roleB].InspectReplica(t.Context(), w.volume(), 3)
	t.Log(err)
	if err == nil {
		t.Errorf("an answer without the copy of C's journal: %+v", got)
	}
}

// The pointer to the installed checkpoint goes back to the one before, while the copies begin
// behind the newer one. The older checkpoint must not be joined with them.
func TestReviewHb5N6aThePointerGoesBack(t *testing.T) {
	w := newStartWorld(t, 7808)
	w.slots(roleC, roleB, roleC)
	first := w.published()
	w.resynced(first)
	disk := w.hook[roleB].Simulator
	before := diskFiles(t, disk)
	w.slots(roleC, roleB, roleC) // B lacks these
	second := w.published()
	order := w.ordered()
	if err := w.installs(t.Context(), order); err != nil {
		t.Fatal(err)
	}
	w.readOn(second)
	w.completes()
	last := w.slots(roleC)
	w.fed(roleB)
	w.begun(roleB, last, &second)
	back := 0
	for name, raw := range diskFiles(t, disk) {
		old, had := before[name]
		if !had || old == raw || !strings.HasSuffix(name, "ROOT") {
			continue
		}
		f, err := disk.Open(t.Context(), name, os.O_WRONLY|os.O_TRUNC, 0)
		if err == nil {
			_, err = f.WriteAt(t.Context(), []byte(old), 0)
			err = errors.Join(err, f.Sync(t.Context()), f.Close())
		}
		if err != nil {
			t.Fatal(err)
		}
		back++
	}
	if back != 1 {
		t.Fatal("pointers put back:", back)
	}
	for _, slot := range []uint64{3, second.Manifest.Cut.Slot.Serial, last} {
		got, err := w.svc[roleB].InspectReplica(t.Context(), w.volume(), slot)
		t.Log(slot, err)
		if err == nil {
			t.Errorf("slot %d: %+v", slot, got)
		}
		w.unused(roleB)
	}
}
