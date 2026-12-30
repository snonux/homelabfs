package normalnode

// A takeover over an origin that came back before (task ad5): its next launch goes on in the journal of the one before it
// (docs/design/Lab-mount.md, "Again").

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/vfs"
)

// cameBack are B and C of a world in which C wrote, came back and wrote twice more in the same journal. C reports by a third
// launch, which goes on there too. The copy of A's journal is at C alone. edit may change what C has on its disk.
func cameBack(t *testing.T, seed uint64, edit func(h *finishedSlot, own []record.NormalRef) []record.NormalRef) (w *lastWorld, b, c *reported, p *pairOf) {
	t.Helper()
	statedSettings.Store(seed, record.SettingsManifest(false))
	t.Cleanup(func() { statedSettings.Delete(seed) })
	v := successorWorld(t, seed)
	second := record.Launch{Node: v.nodes[roleC].launch.Node, Incarnation: id(221)}
	h := publishedSlot(t, v, 1)
	h.succeeds(second)
	h.goesOn(second, h.c.Journal)
	h.goesOn(second, h.c.Journal)
	var out [2]*reported
	for i, role := range []int{roleB, roleC} {
		disk, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
		if err != nil {
			t.Fatal(err)
		}
		out[i] = newReported(t, v.authority, disk, v.nodes[role].launch)
	}
	b, c = out[0], out[1]
	c.starts = append(c.starts, second)
	ofB := originStream(v.authority, v.nodes[roleB].launch.Node, id(66))
	b.holds(ofB, [][]byte{ownFrameOf(t, ofB, 1, v.nodes[roleB].launch)})
	own := h.streams[h.c]
	if edit != nil {
		own = edit(h, own)
	}
	raws := func(refs []record.NormalRef) (out [][]byte) {
		for _, ref := range refs {
			out = append(out, h.frames[ref])
		}
		return out
	}
	c.holds(h.c, raws(own))
	p = pairOfNodes(t, b, c)
	atC := p.nodes[second.Node]
	atC.current = h.c.Journal
	if err := atC.endWork(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := atC.storeFrames(t.Context(), h.a, raws(h.streams[h.a])); err != nil {
		t.Fatal(err)
	}
	v.nodes[roleA].r.roles.cfg.Limits.Ledger = 256 // as a takeover needs it
	return &lastWorld{claimWorld: &claimWorld{clientWorld: v.clientWorld}}, b, c, p
}

// holds puts frames into an own journal, as earlier launches left it.
func (r *reported) holds(stream record.OriginStream, frames [][]byte) {
	r.t.Helper()
	j, err := NewSharedJournals(r.disk, r.limits).Journal(r.t.Context(), stream)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, raw := range frames {
		if _, err := j.Append(r.t.Context(), raw); err != nil {
			r.t.Fatal(err)
		}
	}
}

// The writes of both launches of C, and nothing else, are in the view that B and C build after the loss of A. The third launch
// of C reports in that journal too.
func TestATakeoverOverAnOriginThatCameBack(t *testing.T) {
	w, b, c, p := cameBack(t, 7701, nil)
	sets, err := p.exchange(b, c)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(sets[1].Records); n != 3 || sets[1].Stream.Journal != p.nodes[c.starts[0].Node].current {
		t.Fatalf("%d records in journal %s", n, sets[1].Stream.Journal)
	}
	p.givesUpA(w.authority)
	agreed, err := p.agrees(b, c)
	if err != nil {
		t.Fatal(err)
	}
	c.crash()
	atB, in := w.view(p.nodes[b.starts[0].Node], p.promise, agreed)
	atC, _ := w.view(c.launchAgain(), p.promise, agreed)
	if atB.Digest() != atC.Digest() {
		t.Fatal("B and C build two views")
	}
	launches := map[record.Launch]int{}
	for _, slot := range selection.Select(in.Survey).Cut {
		raw, ok := in.Grants.Grant(slot.Grant)
		f, err := record.DecodeNormal(raw)
		if g, is := f.Payload.(record.NormalGrant); ok && err == nil && is && slot.Outcome == selection.OutcomeCommit {
			launches[g.OriginLaunch]++
		}
	}
	if files := contents(atB.Inherited().Files); len(files) != 3 || launches[c.starts[0]] != 1 || launches[c.starts[1]] != 2 {
		t.Fatalf("%v, %v", files, launches)
	}
}

// Without the report between them, that journal has two writers. No report is made of it, and the launch is named.
func TestATakeoverOverAJournalWithTwoWriters(t *testing.T) {
	_, b, c, p := cameBack(t, 7702, func(h *finishedSlot, own []record.NormalRef) (out []record.NormalRef) {
		for _, ref := range own {
			r := reviewBootstrapRecord(h.t, h.frames, ref)
			if _, report := r.Payload.(record.LifetimeReport); report {
				continue
			}
			r.Sequence = uint64(len(out) + 1)
			raw, next := reviewBootstrapEncode(h.t, r)
			h.frames[next] = raw
			out = append(out, next)
		}
		return out
	})
	_, err := p.nodes[c.starts[0].Node].seal(t.Context())
	if !errors.Is(err, ErrReportDisk) || !strings.Contains(err.Error(), "launch "+c.starts[1].Incarnation.String()+" goes on behind launch") {
		t.Fatal(err)
	}
	if _, err := p.exchange(b, c); err == nil {
		t.Fatal("S1 passes")
	}
}
