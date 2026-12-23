package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

var sharedLimits = segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 64 << 10}, Instances: 64}

// newSharedRoleWorld is the role world whose journals are SharedJournals.
func newSharedRoleWorld(t *testing.T, seed uint64) (*simWorld, *roleBus, [roles]*SharedJournals) {
	t.Helper()
	var shared [roles]*SharedJournals
	w, b := newRoleWorldWith(t, seed, func(role int, c *RoleConfig) {
		shared[role] = NewSharedJournals(c.Journals.(SegmentJournals).Backend, sharedLimits)
		c.Journals = shared[role]
	})
	return w, b, shared
}

// ownJournal is the open journal of role's own stream.
func (b *roleBus) ownJournal(role int, js *SharedJournals) *SharedJournal {
	b.w.t.Helper()
	n := b.w.nodes[role]
	j, err := js.Journal(b.w.t.Context(), originStream(b.w.authority, n.launch.Node, n.r.roles.cfg.Journal))
	if err != nil {
		b.w.t.Fatal(err)
	}
	return j
}

// foreign appends one frame that no role wrote, as a receiver checkpoint or a
// release frame is.
func (b *roleBus) foreign(role int, j *SharedJournal, op byte) {
	b.w.t.Helper()
	err := j.Exclusive(b.w.t.Context(), func() error {
		r := record.NormalRecord{Stream: j.Stream(), Sequence: j.Next(), Operation: id(op),
			Creator: b.w.nodes[role].launch, Payload: record.OriginOpen{Segment: id(70), MaximumBytes: 1024}}
		if n := r.Sequence; n > 1 {
			r.Payload = record.OriginSeal{Segment: id(70), First: n - 1, Last: n - 1, Bytes: 1, SHA256: record.Hash{1}}
		}
		raw, err := record.EncodeNormal(r)
		if err != nil {
			return err
		}
		_, err = j.Append(b.w.t.Context(), raw)
		return err
	})
	if err != nil {
		b.w.t.Fatal(err)
	}
}

// Appends by others between the frames of A's Machine and of a remote origin
// leave no gap and gate neither: both take their positions from the journal.
func TestSharedJournalForeignAppends(t *testing.T) {
	w, b, shared := newSharedRoleWorld(t, 1)
	w.install()
	b.connectAll()
	a, c := b.ownJournal(roleA, shared[roleA]), b.ownJournal(roleC, shared[roleC])
	q, p := b.claim(roleC, "file")
	b.request(q, p)
	op := byte(100)
	for len(b.queue) > 0 { // one foreign frame on each side before every step
		b.foreign(roleA, a, op)
		b.foreign(roleC, c, op+1)
		op += 2
		f := b.queue[0]
		b.queue = b.queue[1:]
		if err := f(); err != nil {
			t.Fatal(err)
		}
	}
	o, err := w.nodes[roleC].r.Origin()
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := o.Status(q.Operation); st.State != origin.Replied {
		t.Fatalf("C's operation: %+v", st)
	}
	for _, j := range []*SharedJournal{a, c} {
		if n := nextSeq(j.OriginSource); n != j.Next() || len(j.Instances()) < 2 {
			t.Fatalf("next %d of %d, %d instances", n, j.Next(), len(j.Instances()))
		}
	}
}

// Every install and role gets the same open journal, and the journal of a
// released role still refuses it.
func TestSharedJournalSurvivesReinstall(t *testing.T) {
	w, b, shared := newSharedRoleWorld(t, 2)
	w.install()
	b.connectAll()
	before := b.ownJournal(roleC, shared[roleC])
	old := w.nodes[roleC].r.roles.origin.source
	b.foreign(roleC, before, 100)
	w.install()
	b.connectAll()
	if b.ownJournal(roleC, shared[roleC]) != before {
		t.Fatal("a second source was opened on the same directory")
	}
	if _, err := old.Append(t.Context(), nil); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a released role wrote: %v", err)
	}
	q, p := b.claim(roleC, "file")
	b.request(q, p)
	if err := b.drain(); err != nil {
		t.Fatal(err)
	}
	o, err := w.nodes[roleC].r.Origin()
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := o.Status(q.Operation); st.State != origin.Replied {
		t.Fatalf("C's operation after the reinstall: %+v", st)
	}
}

// failSync fails every file sync while on.
type failSync struct {
	segment.Backend
	on bool
}

type failSyncFile struct {
	vfs.File
	b *failSync
}

func (b *failSync) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := b.Backend.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	return failSyncFile{f, b}, nil
}

func (f failSyncFile) Stat(ctx context.Context) (vfs.Info, error) {
	return f.File.(vfs.Statter).Stat(ctx)
}

func (f failSyncFile) Sync(ctx context.Context) error {
	if f.b.on {
		return errInjected
	}
	return f.File.Sync(ctx)
}

// A journal with an uncertain append is not handed out again in this
// lifetime, also not by a second look at the disk.
func TestSharedJournalPoisoned(t *testing.T) {
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	backend := &failSync{Backend: disk}
	js := NewSharedJournals(backend, sharedLimits)
	stream := deliveryStream(id(2))
	j, err := js.Journal(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 1, Operation: id(80),
		Creator: record.Launch{Node: id(2), Incarnation: id(99)}, Payload: record.OriginOpen{Segment: id(70), MaximumBytes: 1024}})
	if err != nil {
		t.Fatal(err)
	}
	backend.on = true
	if _, err := j.Append(t.Context(), raw); !errors.Is(err, errInjected) {
		t.Fatalf("append: %v", err)
	}
	backend.on = false
	if _, err := js.Journal(t.Context(), stream); !errors.Is(err, errInjected) {
		t.Fatalf("a poisoned journal was handed out: %v", err)
	}
	if _, _, err := js.Open(t.Context(), stream); !errors.Is(err, errInjected) {
		t.Fatalf("a poisoned journal was opened for a role: %v", err)
	}
	if _, err := NewSharedJournals(backend, sharedLimits).Journal(t.Context(), stream); err != nil {
		t.Fatalf("the next lifetime: %v", err)
	}
}
