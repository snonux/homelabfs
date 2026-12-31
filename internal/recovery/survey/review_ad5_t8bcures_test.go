package survey

// Attacks of the independent review of the cures of T8b (docs/reviews/REVIEW-ad5-t8b.md, "The cures"; task ad5).

import (
	"crypto/sha256"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// saidBy is what the disk d says beside its report, for the node of the report keeper.
func (h *history) saidBy(d Disk, keeper Set) Said {
	h.t.Helper()
	var last []record.NormalRef
	for _, j := range d.Journals {
		end, err := j.Last()
		if err != nil {
			h.t.Fatal(err)
		}
		if end != nil {
			last = append(last, *end)
		}
	}
	return Said{Statements: append(slices.Clone(d.Statements), statementsOf(EndsOfCopies(keeper, last))...), Selected: d.Selected}
}

// digestAt is what a node answers at S5 from its disk d. there is the disk of the other one.
func (h *history) digestAt(d, there Disk, own, other Set) ([]Disk, record.Hash, error) {
	disks, reports, err := Pair(h.auth, d, own, other, h.saidBy(there, own))
	if err != nil {
		return nil, record.Hash{}, err
	}
	out, err := Digest(h.auth, Both{Disks: disks, Reports: reports}, own, other)
	return disks, out, err
}

// Over random histories both nodes come to one digest behind S2. Then one frame of A's copy at one node is taken away, altered,
// doubled or added: either that node has no survey, or the digest is another one. It is equal only if the disks are.
func TestReviewT8bCuresTheDigestOverHistories(t *testing.T) {
	refused, told := 0, 0
	for seed := range uint64(150) {
		h := threeNodes(t, seed)
		for range 1 + h.r.IntN(4) {
			h.write(h.r.IntN(nO), h.r.IntN(5) > 0, 5)
			for range 4 {
				if from, to := h.r.IntN(nO), nB+h.r.IntN(2); from != to {
					h.sync(nA)
					h.copyTo(from, to, h.r.IntN(2) == 0)
				}
			}
		}
		for n := range nO {
			h.sync(n)
		}
		disks, sets := map[int]Disk{}, map[int]Set{}
		for n := nB; n <= nC; n++ {
			disks[n], sets[n] = h.sealedDisk(n)
		}
		b, c := h.behindS2(nB, nC, disks), h.behindS2(nC, nB, disks)
		pairB, atB, err := h.digestAt(b, c, sets[nB], sets[nC])
		if err != nil {
			t.Fatal(seed, err)
		}
		pairC, atC, err := h.digestAt(c, b, sets[nC], sets[nB])
		if err != nil || atB != atC || !reflect.DeepEqual(pairB, pairC) {
			t.Fatalf("seed %d: %x and %x, %v", seed, atB, atC, err)
		}
		i := slices.IndexFunc(c.Journals, func(j Journal) bool { return j.Stream == streamOf(nA) })
		if i < 0 || len(c.Journals[i].Frames) == 0 {
			continue
		}
		a := &c.Journals[i]
		whole := a.Frames
		for how := range 4 {
			k := h.r.IntN(len(whole))
			a.Frames = slices.Clone(whole)
			switch how {
			case 0:
				a.Frames = a.Frames[:k]
			case 1, 2:
				f, err := record.DecodeNormal(whole[k])
				if err != nil {
					t.Fatal(err)
				}
				f.Observed.Seconds++
				if how == 2 { // one more behind the last
					f.Sequence = uint64(len(whole) + 1)
					k = len(whole)
					a.Frames = append(a.Frames, nil)
				}
				if a.Frames[k], err = record.EncodeNormal(f); err != nil {
					t.Fatal(err)
				}
			case 3:
				a.Frames = slices.Insert(a.Frames, k, whole[k])
			}
			pair, got, err := h.digestAt(c, b, sets[nC], sets[nB])
			switch {
			case err != nil:
				refused++
			case got != atB:
				told++
			case !reflect.DeepEqual(pair, pairB):
				t.Fatalf("seed %d, change %d at %d: two surveys and one digest", seed, how, k)
			}
		}
	}
	if refused == 0 || told < 100 {
		t.Fatalf("%d refused, %d told", refused, told)
	}
}

// G1: a node that has an empty copy of a journal of A, of which nobody ever had a frame, never comes to the digest of a node
// without one. S2 brings frames, and there is none to bring, so every attempt ends so.
func TestReviewT8bCuresG1AnEmptyCopyOfA(t *testing.T) {
	h := threeNodes(t, 1)
	h.write(nC, true, 5)
	h.sync(nA)
	disks, sets := map[int]Disk{}, map[int]Set{}
	for n := nB; n <= nC; n++ {
		disks[n], sets[n] = h.sealedDisk(n)
	}
	b, c := h.behindS2(nB, nC, disks), h.behindS2(nC, nB, disks)
	later := streamOf(nA)
	later.Journal = uid(0xbf)
	b.Journals = append(slices.Clone(b.Journals), Journal{Stream: later})
	_, atB, noB := h.digestAt(b, c, sets[nB], sets[nC])
	_, atC, noC := h.digestAt(c, b, sets[nC], sets[nB])
	if noB != nil || noC != nil {
		t.Fatal(noB, noC)
	}
	if atB != atC {
		t.Error("no frame is missing at either node, and the two surveys differ for good")
	}
}

// two is a history in which node C has two launches in one stream: the first is over, and the second goes on in its journal behind a
// LifetimeReport (internal/recovery/serial_returns.go).
type two struct {
	*history
	first record.Launch
	grant record.NormalRef // the last one of the first launch
}

func (h *two) as(l record.Launch, payload any) frame {
	h.t.Helper()
	f := h.put(nC, payload, frame{})
	if l == launchOf(nC) {
		return f
	}
	r, err := record.DecodeNormal(f.raw)
	if err == nil {
		r.Creator = l
		f.raw, err = record.EncodeNormal(r)
	}
	if err == nil {
		f.ref, err = record.NormalReference(f.raw)
	}
	if err != nil {
		h.t.Fatal(err)
	}
	j := h.nodes[nC].journal
	j[len(j)-1] = f
	return f
}

// wrote is one operation of launch l at C. by ends it: l itself, or the next launch, which only declines (steps 2: nobody ended it yet).
func (h *two) wrote(l record.Launch, steps int) (fragment frame) {
	h.t.Helper()
	serial := uint64(len(h.writes) + 1)
	h.writes = append(h.writes, &write{origin: nC, serial: serial, commit: steps > 2, acked: steps > 2})
	slot := record.OrderedSlot{Authority: h.hash, Sequencer: launchOf(nA), Serial: serial}
	g := record.NormalGrant{Authority: h.auth, Slot: slot, Predecessor: h.last, Baseline: sha256.Sum256([]byte("baseline")), Origin: streamOf(nC), OriginLaunch: l,
		Recipient: launchOf(nA), Operation: uid(byte(0x90 + len(h.writes)%16)), Document: document(), Credentials: record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}},
		Mutation: mutation(), Result: record.GrantResult{AcceptedBytes: 3}, NoEffectResult: record.GrantResult{Code: 1}}
	grant := h.put(nA, g, frame{})
	h.grant = grant.ref
	fragment = h.as(l, record.OriginFragment{GrantBytes: grant.raw})
	if steps > 2 {
		h.ends(l, grant.ref, slot, fragment.ref, true, g.Result)
	}
	return fragment
}

func (h *two) ends(l record.Launch, grant record.NormalRef, slot record.OrderedSlot, fragment record.NormalRef, commit bool, value record.GrantResult) {
	h.t.Helper()
	accept := func(phase uint8, target record.NormalRef, through uint64) frame {
		return h.put(nA, record.MemoryAcceptance{Grant: grant, Slot: slot, Origin: streamOf(nC), Recipient: launchOf(nA), Phase: phase, Target: target, DurableThrough: through,
			Dependencies: []record.NormalRef{target}}, frame{})
	}
	c := record.OriginChoice{Grant: grant, Slot: slot, Choice: 2, Fragment: []record.NormalRef{fragment}}
	if commit {
		prepared := accept(1, grant, 0)
		c.Choice, c.Prepared = 1, &prepared.ref
	}
	choice := h.as(l, c)
	accepted := accept(2, choice.ref, choice.ref.Sequence)
	s := h.put(nA, record.SlotSelection{Grant: grant, Slot: slot, Predecessor: h.last, Outcome: c.Choice, Choice: choice.ref, Acceptance: accepted.ref, Volumes: []record.UUID{uid(0x11)}}, frame{})
	h.last = &record.SelectedRef{Slot: slot, Certificate: s.ref}
	h.as(l, record.NormalResult{Grant: grant, Selected: *h.last, Value: value})
}

// returns is the second launch: its report in the same stream, and A's seal of the first one. open is the grant that it left open.
func (h *two) returns(fragments, choices, results []record.NormalRef, open bool) {
	h.t.Helper()
	j := h.nodes[nC].journal
	last := j[len(j)-1].ref
	report := h.as(launchOf(nC), record.LifetimeReport{Authority: h.hash, Old: h.first, Successor: launchOf(nC), Attempt: uid(0x71), VerifiedThrough: last.Sequence, Last: &last,
		Fragments: fragments, Choices: choices, Results: results, Exclusion: record.Hash{1}})
	seal := record.LifetimeSeal{Authority: h.hash, Old: h.first, Successor: launchOf(nC), Attempt: uid(0x71), State: 2, IssuedThrough: uint64(len(h.writes)),
		Grants: []record.NormalRef{h.grant}, Reports: []record.NormalRef{report.ref}, Exclusion: record.Hash{1}}
	if open {
		seal.Unresolved = seal.Grants
	}
	h.put(nA, seal, frame{})
}

// surveys is S1 to S5 with a lost A, and the cut at both nodes.
func (h *two) surveys() (d [2]selection.Decision) {
	h.t.Helper()
	for n := range nO {
		h.sync(n)
	}
	h.nodes[nB].copies[nA] = h.nodes[nA].journal
	h.nodes[nB].copies[nC] = h.nodes[nC].journal[:1] // the rest comes with S2
	disks, sets := map[int]Disk{}, map[int]Set{}
	disks[nB], sets[nB] = h.sealedDisk(nB)
	disks[nC], sets[nC] = h.sealedDisk(nC) // its earlier launch, uid(0x05), is the first one
	var digests [2]record.Hash
	for i, n := range []int{nB, nC} {
		other := nB + nC - n
		at := h.behindS2(n, other, disks)
		pair, reports, err := Pair(h.auth, at, sets[n], sets[other], h.saidBy(h.behindS2(other, n, disks), sets[n]))
		if err == nil {
			digests[i], err = Digest(h.auth, Both{Disks: pair, Reports: reports}, sets[n], sets[other])
		}
		if err != nil {
			h.t.Fatal(err)
		}
		d[i] = h.cutOf(reports)
	}
	if digests[0] != digests[1] || !reflect.DeepEqual(d[0], d[1]) {
		h.t.Fatalf("two surveys: %+v %+v", d[0], d[1])
	}
	return d
}

func newTwo(t *testing.T) *two {
	h := &two{history: threeNodes(t, 3), first: record.Launch{Node: launchOf(nC).Node, Incarnation: uid(0x05)}}
	h.put(nB, record.NormalFrontier{Stream: streamOf(nA)}, frame{}) // B has a journal of its own
	return h
}

// A stream with two launches of C: the first one ended with nothing open, or left a grant that the second one declined, and then the
// second one wrote. Both nodes make one digest, and every write that was answered is in the cut.
func TestReviewT8bCuresTwoLaunchesInOneStream(t *testing.T) {
	for name, open := range map[string]bool{"nothing open": false, "one declined by the next launch": true} {
		t.Run(name, func(t *testing.T) {
			h := newTwo(t)
			f := h.wrote(h.first, 5)
			choice, result := h.nodes[nC].journal[1].ref, h.nodes[nC].journal[2].ref
			fragments, choices, results := []record.NormalRef{f.ref}, []record.NormalRef{choice}, []record.NormalRef{result}
			want := []selection.Outcome{selection.OutcomeCommit, selection.OutcomeCommit}
			if open {
				f = h.wrote(h.first, 2)
				fragments = append(fragments, f.ref)
				want = slices.Insert(want, 1, selection.OutcomeNoEffect)
			}
			h.returns(fragments, choices, results, open)
			if open {
				slot := record.OrderedSlot{Authority: h.hash, Sequencer: launchOf(nA), Serial: 2}
				h.ends(launchOf(nC), h.grant, slot, f.ref, false, record.GrantResult{Code: 1})
			}
			h.wrote(launchOf(nC), 5)
			d := h.surveys()[0]
			if !d.Ready() {
				t.Fatalf("%+v", d.Blocks)
			}
			for i, s := range d.Cut {
				if s.Outcome != want[i] {
					t.Errorf("slot %d is %+v", s.Serial, s)
				}
			}
			if len(d.Cut) != len(want) {
				t.Errorf("%d slots", len(d.Cut))
			}
			if why := h.lost(d); why != "" {
				t.Error(why)
			}
		})
	}
}

// The first launch has to be among the lifetimes of the node, or its frames make the disk one that was not read whole.
func TestReviewT8bCuresAWriterThatNoStartNames(t *testing.T) {
	h := newTwo(t)
	h.wrote(record.Launch{Node: launchOf(nC).Node, Incarnation: uid(0x06)}, 5)
	h.sync(nC)
	r, err := Seal(h.auth, h.promise(), h.disk(nC))
	if err != nil || r.Disk.Unread == "" {
		t.Fatal(err, r.Disk.Unread)
	}
}

// G2: two launches that report in one stream for one attempt. A report of the first that a cut ended goes before the whole one of the
// second, and Find, which passes over such a part in a journal of one launch, takes the two for one broken report.
func TestReviewT8bCuresG2APartOfAReportBeforeAnother(t *testing.T) {
	h := staged(t)
	d := h.disk(nC)
	third := record.Launch{Node: launchOf(nC).Node, Incarnation: uid(0x06)}
	seal := func(by record.Launch, before ...record.Launch) Set {
		d.Reporter, d.Lifetimes = by, append(before, by)
		own := ownOf(&d, streamOf(nC))
		r, err := Seal(h.auth, h.promise(), d)
		if err != nil || r.Disk.Unread != "" {
			t.Fatal(err, r.Disk.Unread)
		}
		s, err := Encode(streamOf(nC), uint64(len(own.Frames))+1, record.Time{Seconds: 9}, r)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	old := record.Launch{Node: launchOf(nC).Node, Incarnation: uid(0x05)}
	part := seal(launchOf(nC), old)
	own := ownOf(&d, streamOf(nC))
	own.Frames = append(slices.Clone(own.Frames), part.Frames[0])
	whole := seal(third, old, launchOf(nC))
	own = ownOf(&d, streamOf(nC))
	own.Frames = append(own.Frames, whole.Frames...)
	got, err := Find(h.auth, h.promise(), own.Frames)
	if errors.Is(err, ErrSet) || len(got) != 1 {
		t.Errorf("the whole report of the second launch is not found: %d, %v", len(got), err)
	}
}

// The order of the writers in a stream is judged: a COMMIT of the first launch behind the report of the second one, with A's seal on
// no disk, makes the disk one that was not read whole. The replay of a replica refuses such a stream too, and no daemon writes one.
func TestReviewT8bCuresTheOrderOfTheWritersIsJudged(t *testing.T) {
	h := newTwo(t)
	h.wrote(h.first, 5)
	f := h.wrote(h.first, 2)
	j := h.nodes[nC].journal
	h.returns([]record.NormalRef{j[0].ref, f.ref}, []record.NormalRef{j[1].ref}, []record.NormalRef{j[2].ref}, true)
	a := &h.nodes[nA].journal
	*a = (*a)[:len(*a)-1] // the seal was in A's memory alone
	h.ends(h.first, h.grant, record.OrderedSlot{Authority: h.hash, Sequencer: launchOf(nA), Serial: 2}, f.ref, true, record.GrantResult{AcceptedBytes: 3})
	h.sync(nC)
	d := h.disk(nC)
	d.Lifetimes = append(d.Lifetimes, h.first)
	if r, err := Seal(h.auth, h.promise(), d); err != nil || !strings.Contains(r.Disk.Unread, "two writers") {
		t.Fatal(err, r.Disk.Unread)
	}
}
