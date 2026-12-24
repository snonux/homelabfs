package tornwitness

import (
	"encoding/json"
	"errors"
	"path"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// ownEnd leaves half of the question's frame on the origin's disk.
func (d disk) ownEnd() *segment.OwnCutEnd {
	d.t.Helper()
	d.copyOf("origin-v3", torn, asked-1)
	d.put(fileOf("origin-v3", torn, frameName(asked)), plainFrame(d.t, torn, asked)[:150])
	end, err := segment.FindOwnCutEnd(d.t.Context(), d.Simulator, torn, segment.OriginLimits{})
	if err != nil || end == nil {
		d.t.Fatalf("%+v, %v", end, err)
	}
	return end
}

// How far a copy reaches is what is whole of it, or what a trim removed from it.
func TestHeldIsWholeOrTrimmed(t *testing.T) {
	d := newDisk(t)
	d.copyOf("replica-v3", torn, 3)
	d.put(fileOf("replica-v3", torn, frameName(4)), plainFrame(t, torn, 4)[:120])
	if r := d.want("a cut frame 4", true, nil); r.Held != 3 || len(r.Cut) != 1 || r.Cut[0] != (CutRecord{StreamText(torn), 4, "OriginSeal"}) {
		t.Errorf("%+v", r)
	}
	raw, err := segment.EncodeOriginAnchor(segment.OriginAnchor{Index: 1, First: 5, Basis: segment.AnchorRelease, LastHash: record.Hash{4}, Checkpoint: record.Hash{5},
		Ref: record.NormalRef{Stream: streamBy(11, 21), Sequence: 4, Creator: record.Launch{Node: id(11), Incarnation: id(91)}, Kind: record.NormalSourceReleaseKind, SHA256: record.Hash{6}}})
	if err != nil {
		t.Fatal(err)
	}
	d = newDisk(t)
	d.put(fileOf("replica-v3", torn, segment.OriginAnchorName(1)), raw)
	if r := d.want("all of it trimmed", true, nil); r.Held != 4 {
		t.Errorf("held %d, want the 4 frames before the anchor", r.Held)
	}
}

// Who confirmed how much: a frontier is the word of the journal's origin, a coverage that
// of its holder, and what the origin says of its own journal is no copy.
func TestConfirmedAndNodes(t *testing.T) {
	peer, third := streamBy(11, 21), streamBy(12, 22)
	cover := func(node byte, through uint64) record.SourceCoverage {
		return record.SourceCoverage{Stream: torn, Holder: record.Launch{Node: id(node), Incarnation: id(91)}, Through: through,
			Last: record.NormalRef{Stream: torn, Sequence: through, Creator: record.Launch{Node: torn.Origin, Incarnation: id(91)}, Kind: record.NormalSeal, SHA256: record.Hash{1}}}
	}
	d := newDisk(t)
	d.copyOf("replica-v3", peer, 1)
	d.put(fileOf("replica-v3", peer, frameName(2)), frontier(t, peer, 2, 3))
	d.put(fileOf("replica-v3", peer, frameName(3)), encode(t, peer, 3, record.NormalFrontier{Stream: torn, Received: 2, Durable: 2,
		Sources: []record.SourceCoverage{cover(10, 5), cover(13, 4)}}))
	d.copyOf("replica-v3", third, 1)
	r := d.want("three words", true, nil)
	if len(r.Confirmed) != 2 || r.Confirmed[id(11).String()] != 3 || r.Confirmed[id(13).String()] != 4 {
		t.Errorf("confirmed %v", r.Confirmed)
	}
	if got, want := strings.Join(r.Nodes, " "), strings.Join([]string{id(10).String(), id(11).String(), id(12).String()}, " "); got != want {
		t.Errorf("nodes %s, want %s", got, want)
	}
}

// The holder of a coverage can be the origin itself. In a cut record its launch must not
// pass for that of a grant, which names no frame.
func TestCutCoverageOfTheOriginItself(t *testing.T) {
	peer := streamBy(11, 21)
	launch := record.Launch{Node: torn.Origin, Incarnation: id(91)}
	for through, want := range map[uint64]bool{asked - 1: true, asked: false} {
		raw := encode(t, peer, 2, record.NormalFrontier{Stream: torn, Received: 1, Durable: 1, Sources: []record.SourceCoverage{{Stream: torn, Holder: launch, Through: through,
			Last: record.NormalRef{Stream: torn, Sequence: through, Creator: launch, Kind: record.NormalSeal, SHA256: record.Hash{1}}}}})
		at := strings.Index(string(raw), string(streamBytes(torn))+string(launch.Node[:])) // the coverage
		for size, clear := range map[int]bool{at + streamSize + 32 + 8: want, at + streamSize + 32 + 7: false, at + streamSize + 16: false} {
			d := newDisk(t)
			d.copyOf("origin-v3", peer, 1)
			d.put(fileOf("origin-v3", peer, frameName(2)), raw[:size])
			if r, err := d.scan(nil); err != nil || r.Clear() != clear {
				t.Errorf("through %d, %d bytes: clear %v, want %v, %v", through, size, r.Clear(), clear, err)
			}
		}
	}
}

// The plan of a repair names other journals whose last frame was cut too. That is a
// finding only if another node than the origin had that beginning.
func TestNoteOfAnotherRepair(t *testing.T) {
	other := streamBy(10, 23)
	plan := func(node byte, sequence uint64) []byte {
		cut := Result{Cut: []CutRecord{{StreamText(torn), sequence, "OriginSeal"}}}
		raw, err := json.Marshal(repairNote{Node: id(10).String(), Question: Question{Stream: other, Sequence: 4}, Witnesses: []Witness{{Node: id(node).String(), Question: Question{Stream: other, Sequence: 4}, Disk: cut}}})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	name := segment.TornEvidenceDirectory(other) + "/s00000000000000000004.ab.0123.json"
	itself, err := json.Marshal(repairNote{Node: id(11).String(), Question: Question{Stream: other, Sequence: 4}, Own: Result{Cut: []CutRecord{{StreamText(torn), asked, "OriginSeal"}}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		why   string
		note  []byte
		clear bool
	}{
		{"the origin had this very end", plan(10, asked), true},
		{"the origin had a later one", plan(10, asked+1), false},
		{"another node had it", plan(11, asked), false},
		{"another node had an older one", plan(11, asked-1), true},
		{"the node that repaired had it", itself, false},
		{"no plan", []byte(StreamText(torn)), false},
	} {
		d := newDisk(t)
		d.put(name, c.note)
		d.want(c.why, c.clear, nil)
		d.want(c.why+", on the origin", c.clear, d.ownEnd())
	}
	d := newDisk(t)
	d.put(segment.TornEvidenceDirectory(streamBy(10, 24))+"/s00000000000000000004.ab.0123.json", plan(10, asked))
	d.want("a plan beside another journal's evidence", false, nil)
	d = newDisk(t)
	d.put(segment.TornEvidenceDirectory(torn)+"/s00000000000000000003.ab.0123.json", []byte(StreamText(torn)))
	d.want("an earlier repair of this journal, on another node than its own", false, nil)
	d = newDisk(t)
	d.put("replica-v3/"+strings.TrimPrefix(name, "origin-v3/"), plan(10, asked))
	d.want("a note where the command writes none", false, nil)
}

// The note of a seal has the seal's number in its name, so the plan says which frame it
// was before.
func TestNoteOfAnEarlierSeal(t *testing.T) {
	for sequence, clear := range map[uint64]bool{asked - 1: true, asked: true, asked + 1: false} {
		d := newDisk(t)
		end := d.ownEnd()
		raw, err := json.Marshal(repairNote{Question: Question{Stream: torn, Sequence: sequence}})
		if err != nil {
			t.Fatal(err)
		}
		d.put(segment.TornEvidenceDirectory(torn)+"/x00000000000000000000.ab.0123.json", raw)
		d.want("a seal before", clear, end)
		d.want("the same on another node", false, nil)
	}
}

// A store that lost its pointer, and an unpublished file that has the journal.
func TestCheckpointStoreWithoutItsPointer(t *testing.T) {
	dir := closurestore.Root + "/" + id(1).String() + "/" + id(5).String()
	d := newDisk(t)
	d.put(dir+"/tmp-1", []byte("cut before anything"))
	d.want("a store whose creation was cut off", true, nil)
	d.put(dir+"/tmp-1", refTo(t, 1))
	d.want("the journal in an unpublished file", false, nil)
	d = newDisk(t)
	d.put(dir+"/artifact-00", []byte("x"))
	if r, err := d.scan(nil); !errors.Is(err, ErrUnread) || !errors.Is(err, closurestore.ErrCorrupt) {
		t.Errorf("%+v, %v", r, err)
	}
}

// Each start of a node is another text, whatever the order of the directory.
func TestStartsText(t *testing.T) {
	one, two := StartsText([]string{"a"}), StartsText([]string{"a", "b"})
	if one == two || two != StartsText([]string{"b", "a"}) || StartsText([]string{"a", "c"}) == two || !strings.HasPrefix(two, "2-") {
		t.Error(one, two)
	}
	good := Question{Stream: torn, Sequence: 1, End: EndText(5, record.Hash{}), Starts: StartsText(nil)}
	for name, bad := range map[string]Question{"sequence": {End: good.End, Starts: good.Starts}, "end": {Sequence: 1, Starts: good.Starts}, "starts": {Sequence: 1, End: good.End}} {
		if bad.Valid() {
			t.Errorf("a question without its %s is whole", name)
		}
	}
	if !good.Valid() {
		t.Error("a whole question is not")
	}
}

// Evidence is settled only by a whole plan for the very frame in its name, at or before the
// question's. An end behind it says that the journal had the frame.
func TestSettledEvidenceNeedsItsPlan(t *testing.T) {
	for _, c := range []struct {
		why            string
		named, planned uint64
		clear          bool
	}{
		{"the same frame", asked, asked, true},
		{"a plan of another frame", asked, asked - 1, false},
		{"a later frame", asked + 1, asked + 1, false},
	} {
		d := newDisk(t)
		end := d.ownEnd()
		name := segment.TornEvidencePath(record.TornTail{Stream: torn, Sequence: c.named, Length: 149, SHA256: record.Hash{1}})
		d.put(name, plainFrame(t, torn, c.named)[:149])
		d.want(c.why+", without a plan", false, end)
		raw, err := json.Marshal(repairNote{Node: torn.Origin.String(), Question: Question{Stream: torn, Sequence: c.planned}})
		if err != nil {
			t.Fatal(err)
		}
		d.put(strings.TrimSuffix(name, "partial")+"0123.json", raw)
		d.want(c.why, c.clear, end)
	}
}

// The plan for another journal says how far each node had this one.
func TestNoteSaysHowFarTheJournalWas(t *testing.T) {
	other := streamBy(10, 23)
	for had, clear := range map[uint64]bool{asked - 1: true, asked: false} {
		raw, err := json.Marshal(repairNote{Node: id(10).String(), Question: Question{Stream: other, Sequence: 4},
			Witnesses: []Witness{{Node: id(13).String(), Question: Question{Stream: other, Sequence: 4}, Disk: Result{Journals: map[string]uint64{StreamText(torn): had}}}}})
		if err != nil {
			t.Fatal(err)
		}
		d := newDisk(t)
		d.put(segment.TornEvidenceDirectory(other)+"/s00000000000000000004.ab.0123.json", raw)
		if r := d.want("a node had it", clear, nil); !strings.Contains(strings.Join(r.Nodes, " "), id(13).String()) {
			t.Errorf("the node that was asked then is not known: %v", r.Nodes)
		}
	}
}

// A copy can end in an older frame of the journal that was cut anywhere.
func TestCopyThatEndsInAnOlderCutFrame(t *testing.T) {
	raw := plainFrame(t, torn, asked-2)
	for size := 1; size < len(raw); size++ {
		d := newDisk(t)
		d.copyOf("replica-v3", torn, asked-3)
		d.put(fileOf("replica-v3", torn, frameName(asked-2)), raw[:size])
		if r := d.want("cut", true, nil); r.Journals[StreamText(torn)] != asked-3 || len(r.Cut) != 1 {
			t.Fatalf("%d bytes: %+v", size, r)
		}
	}
}

// The note of a loss counts for its journal only, also one that was never finished.
func TestNoteOfALoss(t *testing.T) {
	for name, c := range map[string]struct {
		stream record.OriginStream
		file   string
		lost   bool
	}{
		"this journal":      {torn, "lost", true},
		"unfinished":        {torn, "tmp-0123456789abcdef", true},
		"another journal":   {streamBy(10, 21), "lost", false},
		"of another origin": {streamBy(12, 20), "lost", false},
	} {
		d := newDisk(t)
		d.copyOf("replica-v3", torn, asked-1)
		file := fileOf(lostTree, c.stream, c.file)
		d.put(file, nil)
		if r := d.want(name, true, nil); r.Lost != "" != c.lost || c.lost && r.Lost != file {
			t.Errorf("%s: %q", name, r.Lost)
		}
	}
	d := newDisk(t)
	d.put(lostTree+"/lost", nil)
	if _, err := d.scan(nil); !errors.Is(err, ErrUnread) {
		t.Errorf("a note of no journal: %v", err)
	}
}

// A disk is short of a journal, whichever it is, by the word of its own node alone. What
// another node confirmed, in the copy of its journal, says nothing about this disk.
func TestShortByTheOwnWordOnly(t *testing.T) {
	self, peer, third := streamBy(11, 30), streamBy(12, 31), streamBy(12, 32)
	word := func(by record.OriginStream) []byte {
		return encode(t, by, 1, record.NormalFrontier{Stream: third, Received: 3, Durable: 3})
	}
	d := newDisk(t)
	d.copyOf("replica-v3", torn, asked-1)
	d.copyOf("replica-v3", third, 2)
	d.put(fileOf("origin-v3", self, frameName(1)), plainFrame(t, self, 1))
	d.put(fileOf("replica-v3", peer, frameName(1)), word(streamBy(12, 31)))
	d.put(fileOf("replica-v3", torn, frameName(1)), encode(t, torn, 1, record.NormalFrontier{Stream: third, Received: 3, Durable: 3}))
	if r := d.want("the word of others", true, nil); len(r.Short) != 0 {
		t.Errorf("%+v", r.Short)
	}
	d.put(fileOf("origin-v3", self, frameName(1)), word(self))
	r := d.want("the own word", true, nil)
	if want := (ShortCopy{StreamText(third), 2, 3}); len(r.Short) != 1 || r.Short[0] != want {
		t.Errorf("%+v, want %+v", r.Short, want)
	}
}

// An honest origin never has less of a journal than another node can have. The power goes at
// every step of its writes, with seals between them; or its process is killed there, the next
// one reads the journal, and the power goes then. What the delivery could send before the cut,
// or that next process, is on the disk after it.
func TestAnHonestOriginIsNeverShort(t *testing.T) {
	const frames = 5
	by := streamBy(10, 21)
	limit := segment.OriginLimits{Instance: segment.Limits{Segments: 2, Bytes: 1 << 20}}
	sent := func(src *segment.OriginSource) uint64 { return src.Next() - 1 }
	for _, killed := range []bool{false, true} {
		for part := range 3 {
			for n, hit := 0, true; hit; n++ {
				d := newDisk(t)
				d.put(fileOf("origin-v3", by, "x"), nil) // makes the directory
				if err := d.Unlink(t.Context(), fileOf("origin-v3", by, "x")); err != nil {
					t.Fatal(err)
				}
				for dir := segment.OriginDirectory(by); ; dir = path.Dir(dir) { // durable, as the daemon makes them
					if err := d.SyncDir(t.Context(), dir); err != nil {
						t.Fatal(err)
					}
					if dir == "." {
						break
					}
				}
				c := &vfstest.Cut{Simulator: d.Simulator, Left: n, Part: part}
				var others uint64
				if src, err := segment.OpenRollingOriginSource(t.Context(), c, by, limit); err == nil {
					for i := uint64(1); i <= frames && err == nil; i++ {
						_, err = src.Append(t.Context(), plainFrame(t, by, i))
						others = max(others, sent(src))
					}
				}
				hit = c.Hit
				if !hit && others != frames {
					t.Fatalf("without a cut the others can have %d frames", others)
				}
				if killed {
					src, err := segment.OpenRollingOriginSource(t.Context(), d.Simulator, by, limit)
					if err != nil {
						src, _, err = segment.OpenCutOwn(t.Context(), d.Simulator, by, limit)
					}
					if err == nil && src != nil {
						others = max(others, sent(src))
					}
				}
				d.Crash()
				r, err := Scan(t.Context(), d.Simulator, question(), nil)
				if err != nil {
					t.Fatalf("step %d: %v", n, err)
				}
				if has := r.Journals[StreamText(by)]; has < others {
					t.Fatalf("killed %v, part %d, step %d: the origin has %d frames, others can have %d", killed, part, n, has, others)
				}
			}
		}
	}
}
