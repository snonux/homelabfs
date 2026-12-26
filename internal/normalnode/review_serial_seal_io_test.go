package normalnode

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Interpose on the actual journal underlying the stream, and only after
// a remote create has completed. Check the append lock at both I/O sites.
type reviewSealDisk struct {
	segment.Backend
	armed atomic.Pointer[reviewSealFault]
}

type reviewSealFault struct {
	j             *SharedJournal
	path          string
	read          bool
	hit, unlocked atomic.Bool
}

func (f *reviewSealFault) fail() error {
	if f.j.lock.TryLock() {
		f.unlocked.Store(true)
		f.j.lock.Unlock()
	}
	f.hit.Store(true)
	return errInjected
}

func (d *reviewSealDisk) SyncDir(ctx context.Context, name string) error {
	if f := d.armed.Load(); f != nil && !f.read && name == segment.OriginDirectory(f.j.Stream()) {
		return f.fail()
	}
	return d.Backend.SyncDir(ctx, name)
}

func (d *reviewSealDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if f := d.armed.Load(); f != nil && f.read && name == f.path && flag&(os.O_RDWR|os.O_WRONLY) == 0 {
		return nil, f.fail()
	}
	return d.Backend.Open(ctx, name, flag, mode)
}

func TestReviewFirstSealDurability(t *testing.T) {
	for label, read := range map[string]bool{"directory sync": false, "readback": true} {
		t.Run(label, func(t *testing.T) {
			wrap := func(rc *RoleConfig) {
				j := rc.Journals.(SegmentJournals)
				j.Backend = &reviewSealDisk{Backend: j.Backend}
				rc.Journals = j
			}
			c := newClientWorldLimited(t, 9745, ClientOptions{ReadTimeout: 5 * time.Second}, simLimits, wrap, rolls, withRights)
			c.writes(roleC, "first")
			c.net.settle()
			stopAll(t, c.nodes[roleC].r, fence.OriginChoice)
			s := clientSerialSubmission(t, c)
			x := serialExclusion{authority: c.authority, old: c.nodes[roleC].launch, successor: s.Successor, attempt: s.Attempt, exclusion: s.Exclusion, continuous: true}
			cl := c.closureOfA()
			n := cl.serial.Next()
			j := cl.source.source.(*SharedJournal)
			d := c.nodes[roleA].r.roles.cfg.Journals.(*SharedJournals).backend.(*reviewSealDisk)
			f := &reviewSealFault{j: j, read: read, path: fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(j.Stream()), n)}
			d.armed.Store(f)
			out, err := cl.firstSerialSeal(t.Context(), x, s, record.Time{})
			d.armed.Store(nil)
			if !f.hit.Load() || f.unlocked.Load() || err == nil || out.Hold == recovery.Running || out.Durable || len(out.Seal) != 0 {
				t.Fatalf("injected %v unlocked %v err %v hold %v durable %v", f.hit.Load(), f.unlocked.Load(), err, out.Hold, out.Durable)
			}
			next := cl.serial.Next()
			if read && next != n+1 {
				t.Fatal("expected the seal to have been written before readback")
			}
			again, _ := cl.firstSerialSeal(t.Context(), x, s, record.Time{})
			if again.Hold == recovery.Running || again.Durable || cl.serial.Next() != next {
				t.Fatal("retried an uncertain write")
			}
		})
	}
}
