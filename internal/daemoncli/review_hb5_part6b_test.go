package daemoncli

import (
	"context"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attack of the review of a resync beside the lab mount (hb5, part 6b).

// heldReadback is a journal disk whose reads of the installed files wait from the moment that the
// root pointer is renamed: the readback of an install, under the receiver's lock.
type heldReadback struct {
	*vfs.OS
	hold    *copyHold
	waiting *atomic.Bool
}

func (d heldReadback) Rename(ctx context.Context, from, to string) error {
	err := d.OS.Rename(ctx, from, to)
	if err == nil && strings.HasSuffix(to, "/ROOT") {
		d.hold.on.Store(true)
	}
	return err
}

func (d heldReadback) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE == 0 && d.hold.on.Load() && strings.Contains(name, "/root-") {
		d.waiting.Store(true)
		<-d.hold.open
	}
	return d.OS.Open(ctx, name, flag, mode)
}

// C's disk stands still with the readback of its install for longer than the time after which an
// export ends. Clients write on through both mounts, more than the view has room for, and somebody
// asks for an inspection of C meanwhile. No write waits long, and the run goes on behind it. It
// passes without Receiver.turns too: a step waits in lookPin first, without the own stream. The
// race of a pass with an install is simtest's (TestAFlushDoesNotWaitForAnInstall).
func TestReviewHB5Part6bWritesDuringALongReadbackAtC(t *testing.T) {
	if testing.Short() {
		t.Skip("30 s")
	}
	const m = 2
	x := newLabMounts(t, withLabResync, withReplicaInspect)
	cut := &bulkCut{to: x.configs[m].NodeID}
	end, hold, waiting := &copyHold{open: make(chan struct{})}, &copyHold{open: make(chan struct{})}, new(atomic.Bool)
	end.on.Store(true)
	opts := labRetireOptions()
	opts.bulk = cut.dial
	opts.assemble = func(c Config, journal *vfs.OS, r *normalnode.ReplicationConfig) {
		switch c.NodeID {
		case x.configs[0].NodeID:
			r.Roles.Journals = normalnode.NewSharedJournals(heldEnds{journal, end}, opts.journals)
		case x.configs[m].NodeID:
			r.Roles.Journals = normalnode.NewSharedJournals(heldReadback{journal, hold, waiting}, opts.journals)
		}
	}
	x.mounted(opts)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("readback waits: %v\nA: %s\nC: %s", waiting.Load(), x.logs[0], x.logs[m])
		}
	})
	t.Cleanup(end.release)
	t.Cleanup(hold.release)
	w := &labWriter{x: x, file: x.create(0, "file"), content: make([]byte, 4096)}
	if st := x.write(0, w.file, string(w.content)); st != 0 {
		t.Fatal(st)
	}
	w.until("checkpoint", func() bool { return x.copied(0, m) > 0 && x.checkpoints(0).Published > 0 })
	x.fallsBehind(w, cut)
	if err := Run(t.Context(), resyncArgs(x.configs[0], x.configs[0].VolumeID, x.configs[m].NodeID), io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	go func() { // A takes no write while it waits with the end of the order
		for t.Context().Err() == nil && !hold.on.Load() {
			time.Sleep(5 * time.Millisecond)
		}
		end.release()
	}()
	cut.set(false)
	w.until("readback", waiting.Load)
	inspected := make(chan struct{})
	go func() {
		defer close(inspected)
		_ = Run(t.Context(), []string{"replica-inspect", "--config", configName(x.configs[m]), "--volume", x.configs[m].VolumeID, "--slot", "1"}, io.Discard, io.Discard)
	}()
	first, began, longest := w.n, time.Now(), time.Duration(0)
	for w.n < first+100 || time.Since(began) < 14*time.Second {
		at := time.Now()
		w.write()
		longest = max(longest, time.Since(at))
	}
	t.Log(w.n-first, "changes while C read back, the longest took", longest)
	if longest > 5*time.Second {
		t.Error("a write waited", longest)
	}
	hold.release()
	end.release()
	<-inspected
	last := x.lastResult(m)
	x.await("C's frames in B's copy", func() bool { return x.copied(m, 1) >= last })
	w.until("copy of A's journal at C", func() bool { return x.copied(0, m)+200 > x.endOfA() })
	for _, at := range []int{0, 2} {
		if st, got := x.read(at, w.file); st != 0 || got != string(w.content) {
			t.Errorf("READ at daemon %d: %d", at, st)
		}
		if strings.Contains(x.logs[at].String(), labOver) {
			t.Errorf("daemon %d ended the run", at)
		}
	}
}
