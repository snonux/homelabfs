//go:build linux

package daemoncli

// Attacks of the review of hb5, part 7a, with whole daemons.

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
)

// asking inspects daemons without a pause, two callers each, slots 1 to 3.
type asking struct {
	mu               sync.Mutex
	told             map[answerFor]map[string][3]int // by digest, how often each daemon said it
	answers, refused [3]int
	stop             chan struct{}
	all              sync.WaitGroup
}

type answerFor struct {
	slot        uint64
	certificate admin.CertificateOfSlot
}

func (p *proof) asks(who ...int) *asking {
	a := &asking{told: map[answerFor]map[string][3]int{}, stop: make(chan struct{})}
	for _, m := range who {
		for n := range 2 {
			a.all.Go(func() { a.ask(p, m, n) })
		}
	}
	return a
}

func (a *asking) ask(p *proof, m, n int) {
	for i := n; ; i++ {
		select {
		case <-a.stop:
			return
		case <-time.After(time.Millisecond):
		}
		slot := uint64(i%3 + 1)
		got, err := p.inspectOnce(m, slot)
		a.mu.Lock()
		if err != nil {
			a.refused[m]++
		} else {
			a.answers[m]++
			k := answerFor{slot, got.Certificate}
			if a.told[k] == nil {
				a.told[k] = map[string][3]int{}
			}
			by := a.told[k][got.Digest]
			by[m]++
			a.told[k][got.Digest] = by
		}
		a.mu.Unlock()
	}
}

// agrees ends it: one certificate had one digest, at every daemon and at any time.
func (a *asking) agrees(t *testing.T) {
	t.Helper()
	close(a.stop)
	a.all.Wait()
	t.Logf("answers %v, refused %v, %d certificates", a.answers, a.refused, len(a.told))
	for k, digests := range a.told {
		if len(digests) != 1 {
			t.Errorf("slot %d, certificate %+v: %v", k.slot, k.certificate, digests)
		}
	}
}

// Both nodes of the pair are inspected without a pause, from before the takeover until behind it. The takeover ends as ever, and
// whatever they tell is the same for one certificate. Then the lost node comes back, and it and C are inspected while it does and over
// a second takeover, which it wins.
func TestReviewHb5N7aInspectionsAllThroughTwoTakeovers(t *testing.T) {
	l := newWholeLab(t)
	p := l.p
	p.ends()
	p.sameAt(3, 0, 1, 2)

	first := p.asks(1, 2)
	began := time.Now()
	l.stopOne(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Errorf("%+v", c)
	}
	p.await("the first write", func() bool { return l.serves[1].node.Replication().FirstWriteWait() == nil })
	p.await("the gate of C", func() bool { return l.serves[2].etcdGate.keeper.Status().State == etcdgate.Open })
	t.Logf("the first takeover took %v", time.Since(began))
	more := func(at int, names ...string) {
		for _, name := range names {
			p.await("another file", func() bool {
				_, err := p.call(at, clientRoot, createCommand(p.root(at), name))
				return err == nil || errors.Is(err, fsapi.Exists)
			})
		}
	}
	more(2, "more0", "more1", "more2", "more3")
	p.sameAt(3, 1, 2)
	first.agrees(t)

	r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID)
	if err != nil || len(r.Files) != 2 {
		t.Fatalf("%+v, %v", r, err)
	}
	l.mu.Lock()
	l.rig.Boot(l.node(0), 9, true)
	l.mu.Unlock()
	l.boots(0, l.configs[0].AllOriginTakeoverGuestLaunch)
	_, second, _ := l.serves[2].node.Replication().InstalledAuthority()
	l.brings(r.Files[0])
	p.startsOnCopy(0)
	again := p.asks(0, 2)
	p.await("A under the successor", func() bool { return l.follows(second) })
	l.brings(r.Files[1])
	p.sameAt(3, 0, 1, 2)
	began = time.Now()
	l.takesOverFromB(hexHash(second))
	t.Logf("the second takeover took %v", time.Since(began))
	more(0, "again0", "again1", "again2", "again3")
	p.sameAt(3, 0, 2)
	again.agrees(t)
	p.showsAll(2, 0, "behind it all", 0)
}

// What the author saw as torn once each: framesOf reads the journal of a daemon that runs, without its lock. A frame gets its final name
// before its bytes, so such a reader sees one that is cut off. Here are nothing but the journal and that reader, and no frame is lost.
func TestReviewHb5N7aAReaderBesideAWriterSeesATornFrame(t *testing.T) {
	disk, err := openJournalRoot(t.Context(), filepath.Join(t.TempDir(), "journal"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	stream := record.OriginStream{Cluster: uuidN(1), Volume: uuidN(7), Generation: uuidN(3), Configuration: uuidN(4), Epoch: 1, Origin: uuidN(5), Journal: uuidN(6)}
	j, err := normalnode.NewSharedJournals(disk, retentionServeOptions.journals).Journal(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	const frames = 400
	done := make(chan error, 1)
	go func() {
		for n := uint64(1); n <= frames; n++ {
			r := record.NormalRecord{Stream: stream, Sequence: n, Operation: uuidN(9), Creator: record.Launch{Node: stream.Origin, Incarnation: uuidN(8)},
				Payload: record.OriginOpen{Segment: uuidN(70), MaximumBytes: 1024}}
			if n > 1 {
				r.Payload = record.OriginSeal{Segment: uuidN(70), First: n - 1, Last: n - 1, Bytes: 1, SHA256: record.Hash{1}}
			}
			raw, err := record.EncodeNormal(r)
			if err == nil {
				_, err = j.Append(t.Context(), raw)
			}
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	torn, reads := 0, 0
	for over := false; !over; reads++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			over = true
		default:
		}
		if local, err := segment.ReadOriginLocal(t.Context(), disk, stream, retentionServeOptions.journals); err != nil || local.Torn != nil {
			torn++
		}
	}
	local, err := segment.ReadOriginLocal(t.Context(), disk, stream, retentionServeOptions.journals)
	if err != nil || local.Torn != nil || len(local.Frames) != frames {
		t.Fatalf("at rest: %d frames, torn %v, %v", len(local.Frames), local.Torn, err)
	}
	t.Logf("%d of %d reads beside the writer saw a torn end", torn, reads)
}
