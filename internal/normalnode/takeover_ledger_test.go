package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// ledgerOn is the ledger of a launch of id(2) that writes the journal id(50), with nothing
// open yet.
func ledgerOn(disk segment.Backend) streamLedger {
	return streamLedger{NewSharedJournals(disk, sharedLimits), testAuthorityValue(), id(2), id(50)}
}

func (l streamLedger) wantLast(t *testing.T, why string, journal record.UUID, n uint64) {
	t.Helper()
	ref, state, err := l.Last(t.Context())
	if err != nil || state != participant.HasLast || ref == nil || ref.Stream != earlierJournal(journal) || ref.Sequence != n {
		t.Fatalf("%s: %+v, state %d, %v; want frame %d of %s", why, ref, state, err, n, journal)
	}
	want, err := record.NormalReference(ownFrame(t, ref.Stream, n))
	if err != nil || *ref != want {
		t.Fatalf("%s: %+v is not the frame %+v (%v)", why, *ref, want, err)
	}
}

func (l streamLedger) wantError(t *testing.T, why string, want error) {
	t.Helper()
	ref, state, err := l.Last(t.Context())
	if err == nil || ref != nil || state != 0 || want != nil && !errors.Is(err, want) {
		t.Fatalf("%s: %+v, state %d, %v; want no answer and %v", why, ref, state, err, want)
	}
}

func (l streamLedger) wantEmpty(t *testing.T, why string) {
	t.Helper()
	if refs, ram, err := l.Preserve(t.Context()); err != nil || ram != participant.RAMEmpty || len(refs) != 0 || l.MaxPending() != 0 {
		t.Fatalf("%s: %v, RAM %d, %v", why, refs, ram, err)
	}
}

func TestLedgerNamesTheLastFrame(t *testing.T) {
	disk := newSyncDisk(t)
	l := ledgerOn(disk)
	if ref, state, err := l.Last(t.Context()); err != nil || ref != nil || state != participant.NoLast {
		t.Fatalf("a node that never wrote: %+v, state %d, %v", ref, state, err)
	}
	l.wantEmpty(t, "a node that never wrote")
	if exists(disk, segment.OriginDirectory(earlierJournal(id(50)))) {
		t.Fatal("the question made a journal")
	}

	// Journals that are not this node's under this authority, and one without a frame.
	other := earlierJournal(id(70))
	other.Configuration = id(16)
	writeJournal(t, disk, other, 2)
	other = deliveryStream(id(3))
	other.Journal = id(71)
	writeJournal(t, disk, other, 2)
	writeJournal(t, disk, earlierJournal(id(63)), 0)
	if ref, state, err := l.Last(t.Context()); err != nil || ref != nil || state != participant.NoLast {
		t.Fatalf("other journals: %+v, state %d, %v", ref, state, err)
	}

	writeJournal(t, disk, earlierJournal(id(61)), 2)
	writeJournal(t, disk, earlierJournal(id(60)), 4)
	l.wantLast(t, "two earlier journals", id(61), 2)
	l.wantLast(t, "a repeat", id(61), 2)
	ledgerOn(disk).wantLast(t, "the next launch", id(61), 2)

	own, err := l.journals.Journal(t.Context(), earlierJournal(id(50)))
	if err != nil {
		t.Fatal(err)
	}
	l.wantLast(t, "its own journal is empty", id(61), 2)
	if _, err := own.Append(t.Context(), ownFrame(t, own.Stream(), 1)); err != nil {
		t.Fatal(err)
	}
	l.wantLast(t, "its own journal", id(50), 1)
	l.wantEmpty(t, "its own journal")
}

// trimAll removes every frame of stream, which has 4: one full instance and the frame after it.
func trimAll(t *testing.T, disk *syncDisk, stream record.OriginStream) {
	t.Helper()
	dir := segment.OriginDirectory(stream)
	names, err := journalFiles(t.Context(), disk, dir)
	if err != nil {
		t.Fatal(err)
	}
	ref := func(n uint64) record.NormalRef {
		r, err := record.NormalReference(ownFrame(t, stream, n))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	basis := ref(4)
	basis.Stream.Journal, basis.Kind = id(99), record.NormalSourceReleaseKind // a frame of a later journal
	anchor := segment.OriginAnchor{Index: 1, First: 4, LastHash: ref(3).SHA256, Basis: segment.AnchorRelease, Ref: basis, Checkpoint: record.Hash{1}}
	for _, name := range names {
		if !strings.HasPrefix(name, "s") {
			f, err := disk.Open(t.Context(), dir+"/"+name, os.O_RDONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			b := make([]byte, 4096)
			n, err := f.ReadAt(t.Context(), b, 0)
			if err != nil && !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
			anchor.PreviousSeal = sha256.Sum256(b[:n])
			_ = f.Close()
		}
		if err := disk.Unlink(t.Context(), dir+"/"+name); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := segment.EncodeOriginAnchor(anchor)
	if err != nil {
		t.Fatal(err)
	}
	f, err := disk.Open(t.Context(), dir+"/"+segment.OriginAnchorName(1), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(t.Context(), raw, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// Trimmed frames were there: another journal gives the last frame, or nobody can.
func TestLedgerOverATrimmedJournal(t *testing.T) {
	disk := newSyncDisk(t)
	writeJournal(t, disk, earlierJournal(id(61)), 4)
	trimAll(t, disk, earlierJournal(id(61)))
	ledgerOn(disk).wantError(t, "all of it trimmed", errTrimmed)
	writeJournal(t, disk, earlierJournal(id(60)), 1)
	ledgerOn(disk).wantLast(t, "another has a frame", id(60), 1)
}

// One journal that cannot be read gives no answer, whatever the others have.
func TestLedgerOverABadJournal(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, disk *syncDisk){
		"torn, first": func(t *testing.T, disk *syncDisk) { tear(t, disk, earlierJournal(id(60)), 3) },
		"torn, last":  func(t *testing.T, disk *syncDisk) { tear(t, disk, earlierJournal(id(61)), 3) },
		"only a piece": func(t *testing.T, disk *syncDisk) {
			writeJournal(t, disk, earlierJournal(id(62)), 0)
			tear(t, disk, earlierJournal(id(62)), 1)
		},
		"a hole": func(t *testing.T, disk *syncDisk) {
			if err := disk.Unlink(t.Context(), segment.OriginDirectory(earlierJournal(id(60)))+"/s00000000000000000001.hfsn"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			disk := newSyncDisk(t)
			writeJournal(t, disk, earlierJournal(id(60)), 2)
			writeJournal(t, disk, earlierJournal(id(61)), 2)
			spoil(t, disk)
			l := ledgerOn(disk)
			l.wantError(t, name, nil)
			own, err := l.journals.Journal(t.Context(), earlierJournal(id(50)))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := own.Append(t.Context(), ownFrame(t, own.Stream(), 1)); err != nil {
				t.Fatal(err)
			}
			l.wantError(t, name+", with a frame of its own", nil)
		})
	}
}

// The last append of an earlier launch ended in a power cut or an error before its sync. A
// frame that is named is there after the next power cut, and a sync that fails names none.
func TestLedgerPowerCutAtEverySync(t *testing.T) {
	prepare := func() *syncDisk {
		disk := newSyncDisk(t)
		writeJournal(t, disk, earlierJournal(id(60)), 1)
		stream := earlierJournal(id(61))
		writeJournal(t, disk, stream, 1)
		j, err := NewSharedJournals(disk, sharedLimits).Journal(t.Context(), stream)
		if err != nil {
			t.Fatal(err)
		}
		disk.failAt = disk.syncs + 1
		if _, err := j.Append(t.Context(), ownFrame(t, stream, 2)); !errors.Is(err, errInjected) {
			t.Fatalf("append: %v", err)
		}
		disk.syncs, disk.failAt = 0, 0
		return disk
	}
	for step := 1; ; step++ {
		disk := prepare()
		disk.failAt = step
		l := ledgerOn(disk)
		ref, _, err := l.Last(t.Context())
		if disk.syncs < step {
			if err != nil || ref == nil || step < 5 {
				t.Fatalf("only %d syncs: %+v, %v", step-1, ref, err)
			}
			disk.failAt = 0
			disk.Crash()
			ledgerOn(disk).wantLast(t, "after the power cut", id(61), 2)
			return
		}
		if !errors.Is(err, errInjected) || ref != nil {
			t.Fatalf("sync %d failed: %+v, %v", step, ref, err)
		}
		l.wantLast(t, fmt.Sprintf("a repeat after sync %d", step), id(61), 2)
		disk.Crash()
		ledgerOn(disk).wantLast(t, fmt.Sprintf("a power cut after sync %d and a repeat", step), id(61), 2)

		disk = prepare() // without the repeat: the frame may be gone, the one before it not
		disk.failAt = step
		if _, _, err := ledgerOn(disk).Last(t.Context()); err == nil {
			t.Fatalf("sync %d failed unseen", step)
		}
		disk.Crash()
		if ref, _, err := ledgerOn(disk).Last(t.Context()); err != nil || ref == nil || ref.Stream != earlierJournal(id(61)) {
			t.Fatalf("a power cut at sync %d: %+v, %v", step, ref, err)
		}
	}
}

// An append whose sync failed is neither pending nor absent: no answer in this launch.
func TestLedgerAfterAnUncertainWrite(t *testing.T) {
	disk := newSyncDisk(t)
	writeJournal(t, disk, earlierJournal(id(60)), 1)
	l := ledgerOn(disk)
	own, err := l.journals.Journal(t.Context(), earlierJournal(id(50)))
	if err != nil {
		t.Fatal(err)
	}
	disk.failAt = disk.syncs + 1
	if _, err := own.Append(t.Context(), ownFrame(t, own.Stream(), 1)); !errors.Is(err, errInjected) {
		t.Fatalf("append: %v", err)
	}
	for range 2 {
		l.wantError(t, "after an uncertain write", errUncertainWrite)
		if refs, ram, err := l.Preserve(t.Context()); !errors.Is(err, errUncertainWrite) || ram != 0 || refs != nil {
			t.Fatalf("D4 after an uncertain write: %v, RAM %d, %v", refs, ram, err)
		}
	}
}

// Another writer's append is waited for, and not longer than the request.
func TestLedgerWaitsForARunningAppend(t *testing.T) {
	disk := newSyncDisk(t)
	l := ledgerOn(disk)
	own, err := l.journals.Journal(t.Context(), earlierJournal(id(50)))
	if err != nil {
		t.Fatal(err)
	}
	in, out, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- own.Exclusive(context.Background(), func() error {
			close(in)
			<-out
			_, err := own.Append(context.Background(), ownFrame(t, own.Stream(), 1))
			return err
		})
	}()
	<-in
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := l.Preserve(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("D4: %v", err)
	}
	if _, _, err := l.Last(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("C2: %v", err)
	}
	close(out)
	l.wantLast(t, "after the append", id(50), 1)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Work of A, B and C is cut off after each message. At each place nothing is pending in any
// of them, and a power cut there takes back no frame that the ledger names.
func TestLedgerInEachRole(t *testing.T) {
	named := map[int]bool{}
	for cut := 0; ; cut++ {
		var disks [roles]*syncDisk
		var shared [roles]*SharedJournals
		w, b := newRoleWorldWith(t, 7, func(role int, c *RoleConfig) {
			disks[role] = newSyncDisk(t)
			shared[role] = NewSharedJournals(disks[role], sharedLimits)
			c.Journals = shared[role]
		})
		w.install()
		b.connectAll()
		q, p := b.claim(roleC, "file")
		b.request(q, p)
		for range cut {
			if len(b.queue) == 0 {
				break
			}
			f := b.queue[0]
			b.queue = b.queue[1:]
			if err := f(); err != nil {
				t.Fatal(err)
			}
		}
		for role, n := range w.nodes {
			journal := n.r.roles.cfg.Journal
			l := streamLedger{shared[role], w.authority, n.launch.Node, journal}
			l.wantEmpty(t, fmt.Sprintf("role %d after %d messages", role, cut))
			ref, state, err := l.Last(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			named[role] = named[role] || state == participant.HasLast
			disks[role].Crash()
			next := streamLedger{NewSharedJournals(disks[role], sharedLimits), w.authority, n.launch.Node, id(251)}
			after, again, err := next.Last(t.Context())
			if err != nil || again != state || ref != nil && (after == nil || *after != *ref) {
				t.Fatalf("role %d after %d messages: %+v before the power cut, %+v after it, %v", role, cut, ref, after, err)
			}
		}
		if len(b.queue) == 0 {
			break
		}
	}
	if !named[roleA] || !named[roleC] {
		t.Fatalf("the run wrote too little: %v", named)
	}
}

// The steps of a held node name what its journals have: on C, and on the node that was A,
// where the RAM of the launch before is lost.
func TestHeldNodeNamesItsFrames(t *testing.T) {
	for name, ram := range map[string]participant.RAM{"C": participant.RAMEmpty, "A": participant.RAMLost} {
		t.Run(name, func(t *testing.T) {
			disk := newSyncDisk(t)
			h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
			if name == "A" {
				h.change(func(a *record.NormalAuthority) { a.Sequencer = record.Launch{Node: id(2), Incarnation: id(30)} })
				raw, err := record.EncodeNormalAuthority(h.auth)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(h.cfg.Replication.AuthorityFile, raw, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			start := func(journal record.UUID) *Node {
				h.cfg.Replication.Roles = &RoleConfig{Committed: StoreBaseline{Store: roleStore(t, h.auth), Exclusive: new(sync.Mutex), Limits: storeLimits, MaxBytes: 1 << 20},
					Trust: allowChecks{}, Journals: NewSharedJournals(disk, sharedLimits), Carrier: carrier{}, Journal: journal, PermissionView: id(77), Budget: viewBudget(t), Limits: simLimits}
				return h.start()
			}
			writeJournal(t, disk, earlierJournal(id(60)), 3)
			n := h.start() // without role state, which this launch does not need
			p, err := record.DecodeTransitionPromise(h.promise(5))
			if err != nil {
				t.Fatal(err)
			}
			if r, err := n.Promises().Promise(t.Context(), h.auth, p, h.grants); err != nil || r.Outcome != promise.Accepted {
				t.Fatal(r, err)
			}
			if err := n.Close(); err != nil {
				t.Fatal(err)
			}

			n = start(id(51))
			h.held(n, HeldClosed, FloorComplete)
			result := func(step uint16) participant.Result {
				t.Helper()
				r, err := askDoor(t.Context(), h.steps(n), h.ask(n, step))
				if err != nil {
					t.Fatalf("step %d: %v", step, err)
				}
				a, err := participant.DecodeAnswer(r.Answer)
				if err != nil || len(a.Results) != 1 {
					t.Fatalf("step %d: %+v, %v", step, a, err)
				}
				return a.Results[0]
			}
			if r := result(participant.StepPreserve); r.RAM != ram || len(r.Frames) != 0 {
				t.Fatalf("D4: %+v, want RAM %d", r, ram)
			}
			result(participant.StepPromise)
			want, err := record.NormalReference(ownFrame(t, earlierJournal(id(60)), 3))
			if err != nil {
				t.Fatal(err)
			}
			if r := result(participant.StepRights); r.LastState != participant.HasLast || r.Last == nil || *r.Last != want {
				t.Fatalf("C2: %+v, want %+v", r, want)
			}
		})
	}
}
