package normalnode

import (
	"crypto/sha256"
	"maps"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/vfs"
)

// returnsAbove is the return of next with a report, and a seal of A, that begin right before slot: what lies below is in neither.
func (h *finishedSlot) returnsAbove(next record.Launch, slot uint64) (hidden int) {
	h.t.Helper()
	below := map[record.NormalRef]bool{} // grants
	var floor *record.ReportFloor
	var sums []record.Hash
	for _, ref := range h.streams[h.a] {
		if g, ok := reviewBootstrapRecord(h.t, h.frames, ref).Payload.(record.NormalGrant); ok && g.Slot.Serial < slot {
			below[ref] = true
		}
	}
	for i, ref := range h.streams[h.c] {
		if f, ok := reviewBootstrapRecord(h.t, h.frames, ref).Payload.(record.OriginFragment); ok {
			g, err := record.DecodeNormal(f.GrantBytes)
			if err != nil {
				h.t.Fatal(err)
			}
			if g.Payload.(record.NormalGrant).Slot.Serial == slot {
				floor = &record.ReportFloor{Slot: slot, Through: ref.Sequence - 1, Last: h.streams[h.c][i-1], Prefix: recovery.PrefixDigest(sums)}
				break
			}
		}
		sums = append(sums, sha256.Sum256(h.frames[ref]))
	}
	h.ledger = func(l *recovery.Ledger) { // of the launch that ends alone
		of := func(grant record.NormalRef) bool {
			return reviewBootstrapRecord(h.t, h.frames, grant).Payload.(record.NormalGrant).OriginLaunch == h.old
		}
		l.Grants = slices.DeleteFunc(l.Grants, func(g recovery.LedgerGrant) bool { return !of(g.Ref) })
		l.Retained = slices.DeleteFunc(l.Retained, func(a record.NormalRef) bool {
			return !of(reviewBootstrapRecord(h.t, h.frames, a).Payload.(record.MemoryAcceptance).Grant)
		})
		maps.DeleteFunc(l.RetainedFrames, func(a record.NormalRef, _ []byte) bool { return !slices.Contains(l.Retained, a) })
	}
	h.forges(next, func(r *record.LifetimeReport, s *record.LifetimeSeal) {
		above := func(refs []record.NormalRef) (out []record.NormalRef) {
			for _, ref := range refs {
				if ref.Sequence > floor.Through {
					out = append(out, ref)
				}
			}
			hidden += len(refs) - len(out)
			return out
		}
		r.Floor, r.Fragments, r.Choices, r.Results = floor, above(r.Fragments), above(r.Choices), above(r.Results)
		s.Grants = slices.DeleteFunc(slices.Clone(s.Grants), func(g record.NormalRef) bool { return below[g] })
		s.Retained = slices.DeleteFunc(slices.Clone(s.Retained), func(a record.NormalRef) bool {
			return below[reviewBootstrapRecord(h.t, h.frames, a).Payload.(record.MemoryAcceptance).Grant]
		})
	})
	h.old = next
	return hidden
}

// C writes before a first return, behind it, and behind a second one above a floor that hides a write of the launch in between.
// Without A, B and C have all five writes and one view, through all steps of two nodes.
func TestReviewRC2WritesBehindAReturnAboveAFloor(t *testing.T) {
	for _, copied := range []bool{false, true} {
		const seed = 7750
		statedSettings.Store(uint64(seed), record.SettingsManifest(false))
		t.Cleanup(func() { statedSettings.Delete(uint64(seed)) })
		v := newViewWorld(t, seed)
		for _, name := range []string{"one", "two", "three", "four", "five"} {
			v.writes(roleC, name)
			v.seen()
		}
		node := v.nodes[roleC].launch.Node
		second, third := record.Launch{Node: node, Incarnation: id(221)}, record.Launch{Node: node, Incarnation: id(222)}
		h := publishedSlot(t, v, 1)
		h.succeeds(second)
		h.old = second
		h.goesOn(second, h.c.Journal)
		h.goesOn(second, h.c.Journal)
		if hidden := h.returnsAbove(third, 3); hidden == 0 {
			t.Fatal("the floor hides nothing")
		}
		h.goesOn(third, h.c.Journal)
		h.goesOn(third, h.c.Journal)
		var nodes [2]*reported
		for i, role := range []int{roleB, roleC} {
			disk, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
			if err != nil {
				t.Fatal(err)
			}
			nodes[i] = newReported(t, v.authority, disk, v.nodes[role].launch)
		}
		b, c := nodes[0], nodes[1]
		c.starts = append(c.starts, second, third)
		raws := func(refs []record.NormalRef) (out [][]byte) {
			for _, ref := range refs {
				out = append(out, h.frames[ref])
			}
			return out
		}
		ofB := originStream(v.authority, v.nodes[roleB].launch.Node, id(66))
		b.holds(ofB, [][]byte{ownFrameOf(t, ofB, 1, v.nodes[roleB].launch)})
		c.holds(h.c, raws(h.streams[h.c]))
		p := pairOfNodes(t, b, c)
		atC := p.nodes[node]
		atC.current = h.c.Journal
		if copied {
			if err := atC.endWork(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := atC.storeFrames(t.Context(), h.a, raws(h.streams[h.a])); err != nil {
				t.Fatal(err)
			}
		}
		v.nodes[roleA].r.roles.cfg.Limits.Ledger = 256
		w := &lastWorld{claimWorld: &claimWorld{clientWorld: v.clientWorld}}
		if _, err := p.exchange(b, c); err != nil {
			t.Fatal(err)
		}
		p.givesUpA(v.authority)
		agreed, err := p.agrees(b, c)
		if err != nil {
			t.Fatal(err)
		}
		c.crash()
		ofBoth, in := w.view(p.nodes[b.starts[0].Node], p.promise, agreed)
		other, _ := w.view(c.launchAgain(), p.promise, agreed)
		if ofBoth.Digest() != other.Digest() {
			t.Fatal("two views")
		}
		commits := map[record.Launch]int{}
		for _, s := range selection.Select(in.Survey).Cut {
			if s.Outcome == selection.OutcomeCommit {
				commits[s.Origin]++
			}
		}
		if files := contents(ofBoth.Inherited().Files); len(files) != 5 || commits[c.starts[0]] != 1 || commits[second] != 2 || commits[third] != 2 {
			t.Fatalf("copied %v: %v, %v", copied, files, commits)
		}
	}
}
