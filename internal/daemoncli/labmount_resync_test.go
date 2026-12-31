package daemoncli

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// withLabResync adds to a mount that goes on what a resync on request needs, and the inspection.
func withLabResync(c *Config) {
	withLabRetirement(c)
	c.AllOriginNamelessEnd, c.AllOriginReplicaResync, c.AllOriginReplicaInspect = false, true, true
}

// bulkCut ends the bulk connections to one daemon and refuses new ones while it is on, so that
// daemon gets no frame of the others.
type bulkCut struct {
	to   string
	mu   sync.Mutex
	on   bool
	open []*transport.Conn
}

func (b *bulkCut) dial(ctx context.Context, peer fsapi.UUID, dial normalnode.BulkDialer) (*transport.Conn, error) {
	if peer.String() != b.to {
		return dial(ctx, peer)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.on {
		return nil, errors.New("cut off by the test")
	}
	conn, err := dial(ctx, peer)
	if err == nil {
		b.open = append(b.open, conn)
	}
	return conn, err
}

func (b *bulkCut) set(on bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.on = on
	for _, conn := range b.open {
		_ = conn.Close()
	}
	b.open = nil
}

// resyncMounts starts the mount with the key. cut can cut daemon m off. At A the end of an order
// waits until end is released (heldEnds), and with it every other frame of A.
func resyncMounts(t *testing.T, m int, more ...func(*Config)) (x *labMounts, cut *bulkCut, end *copyHold) {
	t.Helper()
	x, end = newLabMounts(t, append([]func(*Config){withLabResync}, more...)...), &copyHold{open: make(chan struct{})}
	cut = &bulkCut{to: x.configs[m].NodeID}
	end.on.Store(true)
	opts := labRetireOptions()
	opts.bulk = cut.dial
	opts.assemble = func(c Config, journal *vfs.OS, r *normalnode.ReplicationConfig) {
		if c.NodeID == x.configs[0].NodeID {
			r.Roles.Journals = normalnode.NewSharedJournals(heldEnds{journal, end}, opts.journals)
		}
	}
	x.mounted(opts)
	t.Cleanup(end.release) // before the daemons stop
	return x, cut, end
}

// labWriter writes one file through both mounts by turns, each write synced, and knows its content.
type labWriter struct {
	x       *labMounts
	file    []byte
	content []byte
	n       int
	limit   int // of the writes in until, 0 for none
}

func (w *labWriter) write() {
	w.x.t.Helper()
	at := w.n * 37 % len(w.content)
	w.x.untilRoom("WRITE", func() uint32 { return w.x.writeAt(w.n%2*2, w.file, at, []byte{byte(w.n)}) })
	w.content[at] = byte(w.n)
	w.n++
}

// until writes on until done, which is asked after some writes. Each write that went through gives
// it a second more: a busy machine makes only one or two of them in a second.
func (w *labWriter) until(what string, done func() bool) {
	w.x.t.Helper()
	for began, before := time.Now(), w.n; !done(); {
		if time.Since(began) > min(40*time.Second+time.Duration(w.n-before)*time.Second, 5*time.Minute) {
			w.x.t.Fatalf("no %s after %d changes: %+v\nA: %s\nB: %s\nC: %s", what, w.n, w.x.checkpoints(0), w.x.logs[0], w.x.logs[1], w.x.logs[2])
		}
		if w.limit != 0 && w.n >= w.limit {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		for range 5 {
			w.write()
		}
	}
}

// A replica that gets no frames falls behind, and then takes the newest checkpoint, while clients
// write through both mounts, more than the view has room for. No call fails, and both mounts have
// every byte. The replica, asked for one slot, has the same files as A.
//
// C has the larger volume. There the third node is asked too. It has no checkpoint, so its view
// begins with the empty volume and has room for the first 255 slots. B has the small volume, with
// room for 63 slots behind its checkpoint.
func TestLabMountResync(t *testing.T) {
	for m, v := range map[int]struct {
		name  string
		more  []func(*Config)
		limit int
		asked []int
	}{1: {"B", nil, 0, []int{0, 1}}, 2: {"C", []func(*Config){withLabLarge}, 230, []int{0, 1, 2}}} {
		t.Run(v.name, func(t *testing.T) {
			x, cut, end := resyncMounts(t, m, v.more...)
			w := &labWriter{x: x, file: x.create(0, "file"), content: make([]byte, 4096), limit: v.limit}
			const before = 3 // C's own first change, the CREATE and the first WRITE
			if st := x.write(0, w.file, string(w.content)); st != 0 {
				t.Fatal(st)
			}
			w.until("checkpoint", func() bool { return x.copied(0, m) > 0 && x.checkpoints(0).Published > 0 })
			x.fallsBehind(w, cut)
			if has, end := x.copied(0, m), x.endOfA(); has+100 > end {
				t.Fatalf("daemon %d is not behind: it has %d of A's %d frames", m, has, end)
			}
			if m == 1 { // with the last 5 writes of until and the 10 below at most 59 slots
				w.limit = int(x.checkpoints(0).ProvenCut) - before + 45
			}
			x.orderedWhile(m, w, cut, end)
			x.inspectedBy(v.asked, m, uint64(before+w.n), 2)
			for range 10 {
				w.write()
			}
			x.inspectedBy(v.asked, m, uint64(before+w.n), 2)
			w.limit = 0
			inspected := uint64(before + w.n)
			full := max(260, w.n+70) // more than either view takes
			w.until("checkpoint behind the order", func() bool {
				o := x.checkpoints(0)
				return w.n > full && o.ProvenCut > inspected && o.Kept == nil && o.Err == nil
			})
			for _, at := range []int{0, 2} {
				if st, got := x.read(at, w.file); st != 0 || got != string(w.content) {
					t.Errorf("READ at daemon %d: %d", at, st)
				}
				if strings.Contains(x.logs[at].String(), labOver) {
					t.Errorf("daemon %d ended the run", at)
				}
			}
			last := x.lastResult(2)
			x.await("B's copy of the newest writes", func() bool { return x.copied(2, 1) >= last })
			t.Log(w.n, "changes")
		})
	}
}

// endOfA is the last frame of A's own journal.
func (x *labMounts) endOfA() (n uint64) {
	x.t.Helper()
	j, err := x.serves[0].roles.Journals.(*normalnode.SharedJournals).Journal(x.t.Context(), x.own(0))
	if err == nil {
		err = j.Exclusive(x.t.Context(), func() error { n = j.Next() - 1; return nil })
	}
	if err != nil {
		x.t.Fatal(err)
	}
	return n
}

// fallsBehind cuts the daemon off until A has a checkpoint of much that it lacks, which A's view
// gave up.
func (x *labMounts) fallsBehind(w *labWriter, cut *bulkCut) {
	x.t.Helper()
	cut.set(true)
	goal := uint64(w.n + 40)
	w.until("checkpoint that the replica needs", func() bool { o := x.checkpoints(0); return o.ProvenCut >= goal && o.Kept == nil })
}

// orderedWhile orders the resync of daemon m by the real command, and follows it to its end, while
// w writes.
func (x *labMounts) orderedWhile(m int, w *labWriter, cut *bulkCut, end *copyHold) {
	x.t.Helper()
	var out bytes.Buffer
	said := make(chan error, 1)
	go func() {
		said <- Run(x.t.Context(), resyncArgs(x.configs[0], x.configs[0].VolumeID, x.configs[m].NodeID), &out, io.Discard)
	}()
	var err error
	w.until("answer to the request", func() bool {
		select {
		case err = <-said:
			return true
		default:
			return false
		}
	})
	var order admin.ReplicaResync
	if err == nil {
		err = json.Unmarshal(out.Bytes(), &order)
	}
	if err != nil {
		x.t.Fatal(err)
	}
	go func() { // A takes no write while it waits with the end
		for x.t.Context().Err() == nil && !x.installedNow(m, order.Checkpoint) {
			time.Sleep(5 * time.Millisecond)
		}
		end.release()
	}()
	cut.set(false)
	w.until("installed checkpoint", func() bool { return x.installed(m) == order.Checkpoint })
	w.until("end of the order", func() bool { return x.policyFor(m).Policy == record.PolicyIncremental })
	if p := x.policyFor(m); p.Serial != order.PolicySerial+1 || p.Reason != record.PolicyReasonResyncComplete {
		x.t.Fatalf("the order %+v ended by %+v", order, p)
	}
}

// installedNow is installed without a verdict about an error, for another goroutine than the test's.
func (x *labMounts) installedNow(m int, d string) bool {
	disk, err := openJournalRoot(x.t.Context(), filepath.Join(x.configs[m].ControlDir, "normal-journal"))
	if err != nil {
		return false
	}
	defer func() { _ = disk.Close() }()
	at, _, ok, err := receiver.InstalledManifest(x.t.Context(), disk, x.auth)
	return err == nil && ok && hex.EncodeToString(at[:]) == d
}
