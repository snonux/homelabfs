package normalnode

import (
	"bytes"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Independent review of task 9d5, slice 6c1: the table itself. See REVIEW-9d5-6c.md.

func r9Cut(serial uint64) record.SelectedRef {
	return record.SelectedRef{Slot: record.OrderedSlot{Serial: serial}, Certificate: record.NormalRef{Sequence: serial}}
}

// Slot 1 is published; slot 2 is recorded and forgotten again and again, as behind an
// open read. Slot 1 is there all the time, so Newest must never say that nothing is.
func TestR9d56c1NewestBesideAFailingPublication(t *testing.T) {
	log, err := NewPublishedLog(failing{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.record(r9Cut(1)); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = log.record(r9Cut(2))
				log.forget(r9Cut(2))
			}
		}
	})
	none := 0
	for range 300_000 {
		if _, ok := log.Newest(); !ok {
			none++
		}
	}
	close(stop)
	wg.Wait()
	if none != 0 {
		t.Errorf("%d of 300000 times no slot at all was published", none)
	}
}

// The identical authority is installed again: A keeps its table, and the answers on the
// new session are the first ones.
func TestR9d56c1TheSameAuthorityAgain(t *testing.T) {
	c, first := answersWorld(t, 62100)
	cl := c.closureOfA()
	c.install()
	c.net.open(roleA, roleB)
	if c.closureOfA() != cl {
		t.Fatal("another closure")
	}
	for _, serial := range []uint64{3, 1} {
		// C's new origin does not know the operation and ends the session after the answer.
		c.ac = c.net.open(roleA, roleC)
		c.again(first[serial], serial == 1)
		s := c.talks()[serial]
		if len(s.accepted) != 2 || len(s.published) != 2 || !bytes.Equal(s.accepted[0], s.accepted[1]) || s.published[0] != s.published[1] {
			t.Fatalf("slot %d: %d and %d answers; A: %v", serial, len(s.accepted), len(s.published), c.net.carriers[roleA].LastError())
		}
	}
	c.net.open(roleA, roleC)
	c.writes(roleC, "four")
}

// What one complete entry costs, with the maps, at the design's bound. It measures in a process of
// its own and takes the median of five: the heap belongs to the whole process, and what earlier
// tests leave behind can go, or grow, between the two looks.
func TestR9d56c1EntryCost(t *testing.T) {
	const own = "HFS_TEST_ENTRY_COST"
	if os.Getenv(own) == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestR9d56c1EntryCost$", "-test.v", "-test.count=1")
		cmd.Env = append(os.Environ(), own+"=1")
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		if err != nil || !bytes.Contains(out, []byte("--- PASS: TestR9d56c1EntryCost")) {
			t.Fatalf("the measuring process: %v", err)
		}
		return
	}
	var each []int64
	for range 5 {
		each = append(each, entryCost(t))
	}
	slices.Sort(each)
	if each[2] > 600 {
		t.Errorf("more than twice what the text says: %d", each)
	}
	if each[2] < 100 { // the answer alone is larger
		t.Errorf("nothing was measured: %d", each)
	}
}

func entryCost(t *testing.T) int64 {
	t.Helper()
	const n = 32_768
	var before, after runtime.MemStats
	table := new(answers)
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&before)
	for serial := uint64(1); serial <= n; serial++ {
		if _, err := table.record(r9Cut(serial)); err != nil {
			t.Fatal(err)
		}
		a := *table.serials[serial] // as finish does
		a.complete = true
		a.grant, a.result, a.accepted = table.at(record.NormalRef{Sequence: 2 * serial}), table.at(record.NormalRef{Sequence: serial}), table.at(record.NormalRef{Sequence: 3 * serial})
		table.serials[serial], table.results[a.result.position] = &a, &a
	}
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&after)
	per := (int64(after.HeapAlloc) - int64(before.HeapAlloc)) / n
	t.Logf("%d bytes for each entry, %d KiB for %d; %d writers, %d slots shared", per, per*n>>10, n, len(table.writers), len(table.slots))
	runtime.KeepAlive(table)
	return per
}

// A fragment around a grant for a slot that A never opened: the memory role refuses its
// order. "A frame that the memory role refuses is dropped."
func TestR9d56c1FragmentOutOfOrderIsNotKept(t *testing.T) {
	c, _ := answersWorld(t, 62200)
	cl, header := c.closureOfA(), c.net.b.header(roleC, roleA)
	tried := false
	for _, f := range c.r9Sent(roleC, roleA) {
		r, err := record.DecodeNormal(f.Body)
		if err != nil {
			continue
		}
		p, ok := r.Payload.(record.OriginFragment)
		if !ok {
			continue
		}
		grant, err := record.DecodeNormal(p.GrantBytes)
		if err != nil {
			t.Fatal(err)
		}
		g := grant.Payload.(record.NormalGrant)
		if g.Predecessor == nil {
			continue
		}
		g.Slot.Serial = 9
		before := *g.Predecessor
		before.Slot.Serial = 8
		g.Predecessor = &before
		for i := range g.Cuts {
			g.Cuts[i].Selected = before
		}
		grant.Payload, grant.Sequence = g, grant.Sequence+1000
		if p.GrantBytes, err = record.EncodeNormal(grant); err != nil {
			t.Fatal(err)
		}
		r.Payload, r.Sequence = p, r.Sequence+100
		frame, err := record.EncodeNormal(r)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := record.NormalReference(frame)
		if err != nil {
			t.Fatal(err)
		}
		err = cl.data(t.Context(), header, ref, frame)
		_, kept := cl.frames.Frame(ref)
		t.Logf("%v; kept %v", err, kept)
		if err == nil {
			t.Fatal("accepted")
		}
		if kept {
			t.Error("refused, and kept for the life of the authority")
		}
		tried = true
	}
	if !tried {
		t.Fatal("no fragment tried")
	}
}

// "An entry that would not give these exact bytes again stays incomplete: the memory
// role answers for it, as before the table." Does it?
func TestR9d56c1IncompleteEntry(t *testing.T) {
	c := newHolderWorld(t, 62300)
	c.writes(roleC, "one")
	c.writes(roleB, "two")
	s := c.talks()[1]
	cl := c.closureOfA()
	cl.published.mu.Lock()
	bad := *cl.published.serials[1]
	bad.complete = false
	delete(cl.published.results, bad.result.position)
	cl.published.serials[1] = &bad
	cl.published.mu.Unlock()
	err := cl.durable(t.Context(), c.net.b.header(roleC, roleA), s.durable)
	now := c.talks()[1]
	t.Logf("%v; %d PUBLISHED and %d acceptances in all", err, len(now.published), len(now.accepted))
	if err != nil || len(now.published) != 2 || len(now.accepted) != 2 {
		t.Error("the memory role does not answer for it")
	}
}
